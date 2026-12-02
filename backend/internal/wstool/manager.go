package wstool

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
)

// Manager 保存所有活跃的 WebSocket 会话，随 rpc.Handler 存活。
//
// 会话表与 ssetool.Manager 结构相近，但不抽公共管理器：gRPC 的 send/halfClose、
// SSE 的单向读、WS 的双向与关闭码差异太大，抽象后每个实现都要回调，
// 阅读成本比重复这几十行更高（设计文档第七节）。
type Manager struct {
	mu           sync.Mutex
	sessions     map[string]*session
	reserved     int
	now          func() time.Time
	janitorEvery time.Duration
	stop         chan struct{}
	stopOnce     sync.Once
	wg           sync.WaitGroup
}

// NewManager 构造会话表并启动空闲/超时回收。
func NewManager() *Manager {
	manager := &Manager{
		sessions:     make(map[string]*session),
		now:          time.Now,
		janitorEvery: janitorInterval,
		stop:         make(chan struct{}),
	}
	manager.wg.Add(1)
	go manager.janitor()
	return manager
}

// Wait 从会话队列取一批消息；没有就挂起直到有数据、结束或超时。
func (m *Manager) Wait(params WaitParams) (*WaitResult, *apperr.Error) {
	current, failure := m.get(params.StreamID)
	if failure != nil {
		return nil, failure
	}
	wait, failure := waitDuration(params.WaitMs)
	if failure != nil {
		return nil, failure
	}
	return current.wait(wait), nil
}

// Send 写一条文本消息，返回它的出站序号。
func (m *Manager) Send(params SendParams) (*SendResult, *apperr.Error) {
	current, failure := m.get(params.StreamID)
	if failure != nil {
		return nil, failure
	}
	seq, failure := current.send(params.Kind, params.Text)
	if failure != nil {
		return nil, failure
	}
	return &SendResult{OutSeq: seq}, nil
}

// Close 终止并回收会话。未知 id 与重复调用都算成功：
// 前端切请求、关面板时不该因为收尾失败弹错误。
func (m *Manager) Close(params CloseParams) *apperr.Error {
	id := strings.TrimSpace(params.StreamID)
	if id == "" {
		return apperr.Invalid("streamId is required")
	}
	code := params.Code
	if code == 0 {
		code = websocket.CloseNormalClosure
	}
	if !validCloseCode(code) {
		return apperr.Invalid("Invalid close code %d", code)
	}
	current, failure := m.get(id)
	if failure != nil {
		// 找不到就是已经结束或已被回收，视作成功。
		return nil
	}
	current.closeWith(code, truncateCloseReason(params.Reason))
	return nil
}

// CloseByRequest 按发起这次握手的请求 ID 关闭会话，返回是否命中。
//
// 连接建立后请求 context 不再约束它，request/cancel 只能靠这个 ID 反查；
// 命中时按正常关闭码收尾，与 ws/close 的语义一致。
func (m *Manager) CloseByRequest(requestID string) bool {
	id := strings.TrimSpace(requestID)
	if id == "" {
		return false
	}

	m.mu.Lock()
	var current *session
	for _, candidate := range m.sessions {
		if candidate.requestID == id {
			current = candidate
			break
		}
	}
	m.mu.Unlock()

	if current == nil {
		return false
	}
	current.closeWith(websocket.CloseNormalClosure, "")
	return true
}

// CloseAll 关闭所有会话并停止回收协程；进程退出不必调用，测试必须调用。
func (m *Manager) CloseAll() {
	m.stopOnce.Do(func() { close(m.stop) })
	m.wg.Wait()

	m.mu.Lock()
	sessions := make([]*session, 0, len(m.sessions))
	for _, current := range m.sessions {
		sessions = append(sessions, current)
	}
	m.sessions = make(map[string]*session)
	m.mu.Unlock()

	for _, current := range sessions {
		current.shutdown(ReasonClosed, "", "Plugin stopped", 0)
	}
}

// reserve 占用一个并发名额。
//
// 名额在 dial 之前占：握手可能几十秒，等建完再数会让上限形同虚设。
func (m *Manager) reserve() *apperr.Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activeCountLocked()+m.reserved >= maxSessions {
		return apperr.Invalid("Too many open WebSocket connections (limit %d); close one first", maxSessions)
	}
	m.reserved++
	return nil
}

func (m *Manager) unreserve() {
	m.mu.Lock()
	if m.reserved > 0 {
		m.reserved--
	}
	m.mu.Unlock()
}

// register 把建好的会话放进表里；名额由 Open 的 reserve 转换而来。
func (m *Manager) register(current *session) *apperr.Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activeCountLocked()+m.reserved > maxSessions {
		return apperr.Invalid("Too many open WebSocket connections (limit %d); close one first", maxSessions)
	}
	// 名额从"握手中的预留"转成"会话"：这里减少预留，Open 那边就不再执行收尾的
	// unreserve。少这一行会让每建一条连接就永久吃掉一个名额。
	if m.reserved > 0 {
		m.reserved--
	}
	m.sessions[current.id] = current
	return nil
}

func (m *Manager) get(id string) (*session, *apperr.Error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, apperr.Invalid("streamId is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.sessions[id]
	if current == nil {
		return nil, apperr.Invalid("WebSocket session not found; it may have been closed or expired")
	}
	return current, nil
}

// activeCountLocked 只数还在跑的会话：已结束的会话要等 grace 才删除，
// 但它们不该继续占用并发名额。
func (m *Manager) activeCountLocked() int {
	count := 0
	for _, current := range m.sessions {
		if !current.ended() {
			count++
		}
	}
	return count
}

func (m *Manager) janitor() {
	defer m.wg.Done()
	ticker := time.NewTicker(m.janitorEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.reap()
		case <-m.stop:
			return
		}
	}
}

// reap 关闭空闲/超时的会话，并清理已经结束超过 grace 的条目。
//
// 超时优先于空闲：两者同时命中时，"会话到点"比"很久没消息"更能解释原因。
func (m *Manager) reap() {
	now := m.now()
	type victim struct {
		current *session
		reason  string
		limit   time.Duration
	}

	victims := make([]victim, 0, 2)
	finished := make([]string, 0, 2)

	m.mu.Lock()
	for id, current := range m.sessions {
		ended, idle, expired, endedAt := current.timing(now)
		switch {
		case ended:
			if now.Sub(endedAt) > endedGrace {
				finished = append(finished, id)
			}
		case expired:
			victims = append(victims, victim{current: current, reason: ReasonExpired, limit: current.maxDuration})
		case idle:
			victims = append(victims, victim{current: current, reason: ReasonIdle, limit: current.idleTimeout})
		}
	}
	m.mu.Unlock()

	for _, item := range victims {
		item.current.shutdown(item.reason, "", "", item.limit)
	}

	if len(finished) > 0 {
		m.mu.Lock()
		for _, id := range finished {
			delete(m.sessions, id)
		}
		m.mu.Unlock()
	}
}

func waitDuration(value int) (time.Duration, *apperr.Error) {
	if value == 0 {
		return time.Duration(defaultWaitMs) * time.Millisecond, nil
	}
	duration := time.Duration(value) * time.Millisecond
	if duration < time.Duration(minWaitMs)*time.Millisecond || duration > time.Duration(maxWaitMs)*time.Millisecond {
		return 0, apperr.Invalid("waitMs must be between %d and %d ms", minWaitMs, maxWaitMs)
	}
	return duration, nil
}

// validCloseCode 校验用户可主动发送的关闭码。
//
// 1005/1006/1015 是"保留给本地报告"的码，不能出现在线上关闭帧里；
// 0–999 与 1016–2999 分别属于未定义与保留区间。
func validCloseCode(code int) bool {
	if code >= 1000 && code <= 1003 {
		return true
	}
	if code >= 1007 && code <= 1014 {
		return true
	}
	return code >= 3000 && code <= 4999
}

func newID() string {
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		return "ws_fallback"
	}
	return "ws_" + hex.EncodeToString(buffer)
}
