package ssetool

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/jlian/dbx-plugin-api-tester/internal/httptool"
	"github.com/jlian/dbx-plugin-api-tester/internal/streamq"
)

const (
	stateOpen  = "open"
	stateEnded = "ended"
)

// session 是一条已建立的事件流。
//
// 读协程只做一件事：解析 → 注释续命 → 事件入队。所有结束路径都汇到 shutdown，
// 由 shutdownOnce 保证"谁先到谁定义原因"，避免用户点终止和读错误同时发生时
// 界面显示一个错误的原因。
type session struct {
	id      string
	stream  *httptool.StreamResponse
	queue   *streamq.Queue[Event]
	cancel  context.CancelFunc
	now     func() time.Time
	started time.Time
	// requestID 是发起这条流的 http/send 请求 ID，供 request/cancel 反查。
	requestID string
	// idleTimeout / maxDuration 在构造后只读，不需要加锁。
	idleTimeout time.Duration
	maxDuration time.Duration
	done        chan struct{}

	mu         sync.Mutex
	lastActive time.Time
	inSeq      int
	state      string
	reason     string
	kind       string
	message    string
	limit      time.Duration
	endedAt    time.Time

	shutdownOnce sync.Once
}

func (s *session) receive() {
	parser := NewParser(s.stream.Body)
	for {
		frame, err := parser.Next()
		if err != nil {
			s.finishRead(err)
			return
		}

		// 注释（心跳）不进程时间线，但必须续命：否则一条只有 ping 的流会被
		// 空闲回收误杀，而服务端明明还在。
		s.touch()
		if frame.Kind == FrameComment {
			continue
		}

		s.mu.Lock()
		s.inSeq++
		seq := s.inSeq
		s.mu.Unlock()

		s.queue.Push(Event{
			Seq:       seq,
			Type:      frame.Type,
			ID:        frame.ID,
			Data:      frame.Data,
			Retry:     frame.Retry,
			Bytes:     frame.Bytes,
			Truncated: frame.Truncated,
			At:        s.now().Sub(s.started).Milliseconds(),
		}, len(frame.Data)+32)
	}
}

// finishRead 把读协程的退出翻译成结束原因。
//
// 用户终止会先把 state 置为 ended 再 cancel，此时读协程拿到的错误只是取消的
// 副作用，不能报成 read_error。
func (s *session) finishRead(err error) {
	s.mu.Lock()
	ended := s.state == stateEnded
	s.mu.Unlock()
	if ended {
		return
	}

	if errors.Is(err, io.EOF) {
		s.shutdown(ReasonEOF, "", "", 0)
		return
	}
	classified := httptool.ClassifyTransportError(err)
	s.shutdown(ReasonReadError, string(classified.Kind), classified.Message, 0)
}

// touch 记录"最近一次收到数据"的时间；空闲回收只认这个，不认 wait。
func (s *session) touch() {
	s.mu.Lock()
	s.lastActive = s.now()
	s.mu.Unlock()
}

// wait 取一批事件；没有就挂起，直到有数据、结束或超时。
func (s *session) wait(wait time.Duration) *WaitResult {
	deadline := time.Now().Add(wait)
	for {
		result := s.collect()
		if len(result.Events) > 0 || result.Ended {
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
// 结束但队列里还有事件时先不报 ended：否则最后一批事件会被前端当成"结束后
// 才到的数据"丢掉。
func (s *session) collect() *WaitResult {
	events := s.queue.Drain(maxWaitEvents, maxWaitBytes)
	if events == nil {
		events = []Event{}
	}

	s.mu.Lock()
	ended := s.state == stateEnded
	inSeq := s.inSeq
	reason := s.reason
	kind := s.kind
	message := s.message
	limit := s.limit
	s.mu.Unlock()

	if ended && !s.queue.Empty() {
		ended = false
	}

	result := &WaitResult{
		Events:  events,
		InSeq:   inSeq,
		Ended:   ended,
		Dropped: s.queue.Dropped(),
	}
	if ended {
		result.Reason = reason
		result.Kind = kind
		result.Message = message
		result.LimitMs = limit.Milliseconds()
	}
	return result
}

// shutdown 是唯一回收出口：标记终态、取消 context、关队列、关连接、唤醒等待者。
// 幂等；原因由先到的一次决定。
func (s *session) shutdown(reason, kind, message string, limit time.Duration) {
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		s.state = stateEnded
		s.reason = reason
		s.kind = kind
		s.message = message
		s.limit = limit
		s.endedAt = s.now()
		s.mu.Unlock()

		if s.cancel != nil {
			s.cancel()
		}
		s.queue.Close()
		if s.stream != nil {
			_ = s.stream.Close()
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
