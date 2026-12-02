package wstool

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/httptool"
	"github.com/jlian/dbx-plugin-api-tester/internal/streamq"
)

const (
	stateOpen  = "open"
	stateEnded = "ended"
)

// session 是一条已建立的 WebSocket 连接。
//
// 三个协程共享它：读协程（帧 → 队列）、心跳协程（ping / 判定断线）、RPC 侧
// 的 send / close。所有结束路径都汇到 shutdown，由 shutdownOnce 保证
// "谁先到谁定义原因"——用户点终止和读错误同时发生时，界面不该显示一个错误的原因。
type session struct {
	id           string
	conn         *websocket.Conn
	queue        *streamq.Queue[Message]
	now          func() time.Time
	started      time.Time
	// requestID 是发起这次握手的 ws/open 请求 ID，供 request/cancel 反查。
	requestID    string
	idleTimeout  time.Duration
	maxDuration  time.Duration
	pingInterval time.Duration
	// readIdle 是"读空闲"上限；字段化是为了测试能把窗口缩短到毫秒级。
	readIdle time.Duration
	done     chan struct{}
	// readDone 在读协程退出时关闭；shutdown 用它判断"还需要发关闭帧吗"。
	readDone chan struct{}
	// onClose 是请求生命周期转交的回调：会话真正结束（且只结束一次）时调用。
	onClose func()

	writeMu sync.Mutex

	mu         sync.Mutex
	lastActive time.Time
	inSeq      int
	outSeq     int
	state      string
	reason     string
	kind       string
	message    string
	limit      time.Duration
	endedAt    time.Time
	closeInfo  *CloseInfo
	// readBroken 在读协程内部准备结束时置位：此时不能等 readDone（它就是当前协程）。
	readBroken bool

	shutdownOnce sync.Once
}

// startReadLoop 配置帧读取并启动读协程。
//
// SetReadLimit 是唯一能拦住超大帧的地方：WS 没有"截断一半继续读"的语义，
// 超过 1 MB 的帧只能以 1009 结束会话。
func (s *session) startReadLoop() {
	s.conn.SetReadLimit(maxMessageBytes)
	_ = s.conn.SetReadDeadline(s.deadline())
	s.conn.SetPongHandler(func(string) error {
		s.touch()
		return s.conn.SetReadDeadline(s.deadline())
	})
	s.conn.SetPingHandler(func(data string) error {
		// 对端 ping 也要续命：它证明连接还活着，即使一直没有业务消息。
		s.touch()
		if err := s.conn.SetReadDeadline(s.deadline()); err != nil {
			return err
		}
		return s.writeControl(websocket.PongMessage, []byte(data), writeTimeout)
	})
	go s.receive()
}

func (s *session) receive() {
	defer close(s.readDone)
	for {
		messageType, data, err := s.conn.ReadMessage()
		if err != nil {
			s.finishRead(err)
			return
		}

		s.touch()
		_ = s.conn.SetReadDeadline(s.deadline())

		kind := KindBinary
		text := ""
		if messageType == websocket.TextMessage {
			kind = KindText
			text = string(data)
		}

		s.mu.Lock()
		s.inSeq++
		seq := s.inSeq
		s.mu.Unlock()

		// 二进制只带长度：把几 MB 的字节塞进 JSON-RPC 响应会把桥和内存一起放大。
		message := Message{
			Seq:       seq,
			Direction: DirectionIn,
			Kind:      kind,
			Text:      text,
			Bytes:     len(data),
			At:        s.now().Sub(s.started).Milliseconds(),
		}
		if s.queue.Push(message, len(data)+64) {
			continue
		}

		// Push 返回 false：队列已关闭（会话正在结束）或暂停超过上限。
		if s.ended() {
			return
		}
		// 界面长时间取不走消息：主动断开并给出明确原因，而不是悄悄丢消息。
		s.shutdownFromRead(ReasonOverflow, "", "Receive buffer overflow", 0)
		return
	}
}

// finishRead 把读协程的退出翻译成结束原因。
//
// 用户终止会先把 state 置为 ended 再发关闭帧，此时读协程拿到的 CloseError
// 只是关闭握手的正常回声，不能覆盖已有原因。
func (s *session) finishRead(err error) {
	s.markReadBroken()
	if s.ended() {
		return
	}

	var closeError *websocket.CloseError
	if errors.As(err, &closeError) {
		clean := closeError.Code != websocket.CloseAbnormalClosure
		s.setCloseInfo(&CloseInfo{Code: closeError.Code, Reason: closeError.Text, Clean: clean})
		kind := ""
		if !clean {
			kind = string(apperr.KindConnection)
		}
		s.shutdown(ReasonPeerClosed, kind, closeError.Text, 0)
		return
	}

	if errors.Is(err, websocket.ErrReadLimit) {
		// gorilla 已经回过 1009；这里只负责把原因和上限说清楚。
		s.setCloseInfo(&CloseInfo{Code: websocket.CloseMessageTooBig, Clean: false})
		s.shutdown(ReasonReadError, string(apperr.KindProtocol),
			fmt.Sprintf("Message exceeds the %d KB limit", maxMessageBytes/1024), 0)
		return
	}

	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		s.setCloseInfo(&CloseInfo{Code: websocket.CloseAbnormalClosure, Clean: false})
		s.shutdown(ReasonPeerClosed, string(apperr.KindConnection), "", 0)
		return
	}

	var netError net.Error
	if errors.As(err, &netError) && netError.Timeout() {
		// 75 秒没有任何消息或 pong：这就是心跳超时，不是普通读错误。
		s.shutdown(ReasonHeartbeat, "", "Heartbeat timed out", 0)
		return
	}

	classified := httptool.ClassifyTransportError(err)
	s.shutdown(ReasonReadError, string(classified.Kind), classified.Message, 0)
}

// startHeartbeat 启动 ping 协程。
//
// 判定顺序与设计一致：先看读空闲（对端是否还活着），再发 ping（维持链路）。
// ping 的写超时用 pongWait：控制帧卡住本身也说明对端不读了。
func (s *session) startHeartbeat() {
	if s.pingInterval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(s.pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if s.ended() {
					return
				}
				if s.idleFor() >= s.readIdle {
					s.shutdown(ReasonHeartbeat, "", "Heartbeat timed out", 0)
					return
				}
				if err := s.writeControl(websocket.PingMessage, nil, pongWait); err != nil {
					s.shutdown(ReasonHeartbeat, string(apperr.KindConnection), err.Error(), 0)
					return
				}
			case <-s.done:
				return
			}
		}
	}()
}

// deadline 返回下一次读超时时刻；readIdle 为零时回落到默认值。
func (s *session) deadline() time.Time {
	idle := s.readIdle
	if idle <= 0 {
		idle = readIdle
	}
	return s.now().Add(idle)
}

// touch 记录"最近一次收到数据"的时间；空闲回收与心跳判定只认这个，不认 wait。
func (s *session) touch() {
	s.mu.Lock()
	s.lastActive = s.now()
	s.mu.Unlock()
}

func (s *session) idleFor() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now().Sub(s.lastActive)
}

func (s *session) ended() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == stateEnded
}

func (s *session) setCloseInfo(info *CloseInfo) {
	s.mu.Lock()
	s.closeInfo = info
	s.mu.Unlock()
}

func (s *session) markReadBroken() {
	s.mu.Lock()
	s.readBroken = true
	s.mu.Unlock()
}

// readStopped 报告读协程是否已经（或即将）退出，shutdown 据此决定要不要写关闭帧。
func (s *session) readStopped() bool {
	s.mu.Lock()
	broken := s.readBroken
	s.mu.Unlock()
	if broken {
		return true
	}
	select {
	case <-s.readDone:
		return true
	default:
		return false
	}
}

// send 写一条文本帧。
//
// 序号在写锁内分配：并发 ws/send 时，"序号顺序"必须和"上线顺序"一致，
// 否则前端的本地回显会和服务端收到消息的顺序对不上。
func (s *session) send(kind, text string) (int, *apperr.Error) {
	if kind == "" {
		kind = KindText
	}
	if kind != KindText {
		return 0, apperr.Invalid("Only text messages can be sent in this version")
	}
	if strings.TrimSpace(text) == "" {
		return 0, apperr.Invalid("Message text is required")
	}
	if len(text) > maxMessageBytes {
		return 0, apperr.Invalid("Message exceeds the %d KB limit", maxMessageBytes/1024)
	}
	if s.ended() {
		return 0, apperr.Invalid("WebSocket session is already closed")
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	s.outSeq++
	seq := s.outSeq
	s.mu.Unlock()

	if err := s.conn.SetWriteDeadline(s.now().Add(writeTimeout)); err != nil {
		s.shutdown(ReasonReadError, string(apperr.KindConnection), err.Error(), 0)
		return 0, apperr.Upstream(apperr.KindConnection, "Cannot send message: %s", err.Error())
	}
	if err := s.conn.WriteMessage(websocket.TextMessage, []byte(text)); err != nil {
		s.shutdown(ReasonReadError, string(apperr.KindConnection), err.Error(), 0)
		return 0, apperr.Upstream(apperr.KindConnection, "Cannot send message: %s", err.Error())
	}
	return seq, nil
}

// writeControl 写控制帧（ping / pong / close）。
//
// WriteControl 可以和 WriteMessage 并发调用，但这里仍然加写锁：
// gorilla 的控制帧写会顺带 flush 写缓冲，和业务帧交错时会破坏帧边界。
func (s *session) writeControl(messageType int, data []byte, timeout time.Duration) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.conn.WriteControl(messageType, data, s.now().Add(timeout))
}

// closeWith 按用户指定的关闭码终止会话，并把这次的关闭码记进 CloseInfo：
// 前端要在状态行里显示"关闭码 1000 · 正常关闭"。
func (s *session) closeWith(code int, reason string) {
	s.setCloseInfo(&CloseInfo{Code: code, Reason: reason, Clean: true})
	s.shutdown(ReasonClosed, "", "", 0)
}

// wait 取一批消息；没有就挂起，直到有数据、结束或超时。
func (s *session) wait(wait time.Duration) *WaitResult {
	deadline := time.Now().Add(wait)
	for {
		result := s.collect()
		if len(result.Messages) > 0 || result.Ended {
			return result
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			result.TimedOut = true
			return result
		}

		select {
		case <-s.queue.Notify():
		case <-s.done:
		case <-time.After(remaining):
		}
	}
}

// collect 清空当前队列并把终态附上。
//
// 结束但队列里还有消息时先不报 ended：否则最后一批消息会被前端当成"结束后
// 才到的数据"丢掉。
func (s *session) collect() *WaitResult {
	messages := s.queue.Drain(maxWaitEvents, maxWaitBytes)
	if messages == nil {
		messages = []Message{}
	}

	s.mu.Lock()
	ended := s.state == stateEnded
	inSeq := s.inSeq
	outSeq := s.outSeq
	reason := s.reason
	kind := s.kind
	message := s.message
	limit := s.limit
	closeInfo := s.closeInfo
	s.mu.Unlock()

	if ended && !s.queue.Empty() {
		ended = false
	}

	result := &WaitResult{
		Messages: messages,
		InSeq:    inSeq,
		OutSeq:   outSeq,
		Ended:    ended,
		Dropped:  s.queue.Dropped(),
	}
	if ended {
		result.Reason = reason
		result.Kind = kind
		result.Message = message
		result.LimitMs = limit.Milliseconds()
		if closeInfo != nil {
			copied := *closeInfo
			result.Close = &copied
		}
	}
	return result
}

// shutdown 是唯一回收出口：标记终态、关队列、发关闭帧、断连、唤醒等待者。
// 幂等；原因由先到的一次决定。
func (s *session) shutdown(reason, kind, message string, limit time.Duration) {
	s.shutdownInternal(reason, kind, message, limit, true)
}

// shutdownFromRead 在读协程内部收尾。
//
// 可以写关闭帧（连接还是通的），但不能等 readDone——那个 channel 要等当前协程
// 返回才会关闭。溢出断开走这条路径：必须让对端看到 1013，而不是一个裸的 TCP 断开。
func (s *session) shutdownFromRead(reason, kind, message string, limit time.Duration) {
	s.markReadBroken()
	s.shutdownInternal(reason, kind, message, limit, false)
}

func (s *session) shutdownInternal(reason, kind, message string, limit time.Duration, waitEcho bool) {
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		s.state = stateEnded
		s.reason = reason
		s.kind = kind
		s.message = message
		s.limit = limit
		s.endedAt = s.now()
		peer := s.closeInfo
		s.mu.Unlock()

		s.queue.Close()

		if s.conn != nil {
			if code, text := closeCodeFor(reason, peer); code != 0 {
				_ = s.writeControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), writeTimeout)
				// 等对端 echo close 帧，超时强制断开，不让"终止"卡住界面。
				// 心跳超时说明对端已经不再响应，等它的 echo 只是拖慢收尾。
				if waitEcho && reason != ReasonHeartbeat && !s.readStopped() {
					select {
					case <-s.readDone:
					case <-time.After(closeGrace):
					}
				}
			}
			_ = s.conn.Close()
		}
		if s.onClose != nil {
			s.onClose()
		}
		close(s.done)
	})
}

// timing 给 janitor 判断空闲与超时用。
func (s *session) timing(now time.Time) (ended bool, idle bool, expired bool, endedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == stateEnded,
		now.Sub(s.lastActive) > s.idleTimeout,
		now.Sub(s.started) > s.maxDuration,
		s.endedAt
}

// closeCodeFor 决定主动断开时发什么关闭码；返回 0 表示不必发（对端已经关了）。
func closeCodeFor(reason string, peer *CloseInfo) (int, string) {
	switch reason {
	case ReasonClosed:
		// 用户终止：用请求里指定的码（closeWith 已写进 closeInfo），缺省 1000。
		if peer != nil && peer.Code != 0 {
			return peer.Code, truncateCloseReason(peer.Reason)
		}
		return websocket.CloseNormalClosure, ""
	case ReasonOverflow:
		return websocket.CloseTryAgainLater, "receive buffer overflow"
	case ReasonIdle, ReasonExpired, ReasonHeartbeat:
		// going away：不是协议错误，只是会话到点/连接已死。
		return websocket.CloseGoingAway, ""
	default:
		// peer_closed / read_error：对端已经关闭或链路已坏，再写只会得到错误。
		return 0, ""
	}
}

// truncateCloseReason 把关闭原因裁到协议允许的 123 字节以内。
//
// 关闭帧的 reason 字段上限是 123 字节（控制帧整体 ≤ 125）；超长时按 UTF-8
// 边界裁剪，避免半个中文字符被截断后编码成非法帧。
func truncateCloseReason(text string) string {
	const limit = 123
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
