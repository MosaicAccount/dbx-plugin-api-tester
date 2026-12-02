package ssetool

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"mime"
	"strings"
	"sync"
	"time"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/httptool"
	"github.com/jlian/dbx-plugin-api-tester/internal/streamq"
)

const (
	defaultIdleTimeout = 3 * time.Minute
	minIdleTimeout     = 30 * time.Second
	maxIdleTimeout     = 15 * time.Minute

	defaultMaxDuration = 30 * time.Minute
	minMaxDuration     = time.Minute
	maxMaxDuration     = 120 * time.Minute

	// maxSessions 限制同时存在的事件流条数。切换请求会自动关旧会话，
	// 两条足够对比；再多只是把内存和排查成本一起放大。
	maxSessions    = 2
	maxQueueEvents = 400
	maxQueueBytes  = 4 * 1024 * 1024
	maxWaitEvents  = 200
	maxWaitBytes   = 3 * 1024 * 1024

	defaultWaitMs = 20000
	minWaitMs     = 5000
	maxWaitMs     = 60000

	janitorInterval = 15 * time.Second
	// endedGrace 让自然结束的会话在表里多留一会儿：wait 可能还没把最后一车
	// 事件取走，立刻删除会让前端收到 "not found" 而不是干净的 ended。
	endedGrace = time.Minute

	// fallbackBodyBytes 是非事件流降级展示时的正文上限，与 HTTP 默认一致。
	fallbackBodyBytes = 3 * 1024 * 1024
)

// Manager 保存所有活跃的 SSE 会话，随 rpc.Handler 存活。
type Manager struct {
	mu           sync.Mutex
	sessions     map[string]*session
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

// Adopt 把一条已经拿到响应头的事件流登记成会话。
//
// 调用方（http/send）已经确认 Content-Type 是 text/event-stream，并且把请求的
// context 取消函数交了出来：会话关闭、空闲回收、到达时长上限都靠它断开连接。
// 失败时会话没有建立，stream 仍归调用方关闭。
func (m *Manager) Adopt(stream *httptool.StreamResponse, cancel context.CancelFunc, params AdoptParams) (*AdoptResult, *apperr.Error) {
	if stream == nil {
		return nil, apperr.Internal("Stream response is required")
	}

	idleTimeout, failure := durationParam(params.IdleTimeoutMs, defaultIdleTimeout, minIdleTimeout, maxIdleTimeout, "idleTimeoutMs")
	if failure != nil {
		return nil, failure
	}
	maxDuration, failure := durationParam(params.MaxDurationMs, defaultMaxDuration, minMaxDuration, maxMaxDuration, "maxDurationMs")
	if failure != nil {
		return nil, failure
	}

	m.mu.Lock()
	tooMany := m.activeCountLocked() >= maxSessions
	m.mu.Unlock()
	if tooMany {
		return nil, apperr.Invalid("Too many open SSE streams (limit %d); close one first", maxSessions)
	}

	now := m.now()
	current := &session{
		id:          newID(),
		stream:      stream,
		queue:       streamq.New[Event](maxQueueEvents, maxQueueBytes),
		cancel:      cancel,
		now:         m.now,
		started:     now,
		requestID:   strings.TrimSpace(params.RequestID),
		lastActive:  now,
		idleTimeout: idleTimeout,
		maxDuration: maxDuration,
		done:        make(chan struct{}),
		state:       stateOpen,
	}

	m.mu.Lock()
	if m.activeCountLocked() >= maxSessions {
		m.mu.Unlock()
		return nil, apperr.Invalid("Too many open SSE streams (limit %d); close one first", maxSessions)
	}
	m.sessions[current.id] = current
	m.mu.Unlock()

	go current.receive()
	return &AdoptResult{StreamID: current.id}, nil
}

// Wait 从会话队列取一批事件；没有就挂起直到有数据、结束或超时。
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

// Close 终止并回收会话。未知 id 与重复调用都算成功。
func (m *Manager) Close(params CloseParams) *apperr.Error {
	id := strings.TrimSpace(params.StreamID)
	if id == "" {
		return apperr.Invalid("streamId is required")
	}

	m.mu.Lock()
	current := m.sessions[id]
	if current != nil {
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	if current != nil {
		current.shutdown(ReasonClosed, "", "", 0)
	}
	return nil
}

// CloseByRequest 按发起这条流的请求 ID 关闭会话，返回是否命中。
//
// request/cancel 走这里而不是只 cancel 请求 context：会话接管生命周期后，
// 取消 context 只会让读循环以 read_error 收尾，用户看到的是"读取失败"而不是
// "已取消"。命中时按 ReasonClosed 收尾，与 sse/stream/close 的语义一致。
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
			delete(m.sessions, candidate.id)
			break
		}
	}
	m.mu.Unlock()

	if current == nil {
		return false
	}
	current.shutdown(ReasonClosed, "", "", 0)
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

func (m *Manager) get(id string) (*session, *apperr.Error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, apperr.Invalid("streamId is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.sessions[id]
	if current == nil {
		return nil, apperr.Invalid("SSE stream not found; it may have been closed or expired")
	}
	return current, nil
}

// activeCountLocked 只数还在跑的会话：已结束的会话要等 grace 才删除，
// 但它们不该继续占用并发名额。
func (m *Manager) activeCountLocked() int {
	count := 0
	for _, current := range m.sessions {
		current.mu.Lock()
		if current.state != stateEnded {
			count++
		}
		current.mu.Unlock()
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

// IsEventStream 判断这次响应能不能按事件流读。
//
// 非 2xx 一律走降级：401/500 的正文往往是 JSON 错误页，按事件流解析只会得到
// 一个空面板，而用户真正想看的是错误原因。
func IsEventStream(stream *httptool.StreamResponse) bool {
	if stream.Status < 200 || stream.Status > 299 {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(stream.ContentType)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "text/event-stream")
}

func durationParam(value int, fallback, minimum, maximum time.Duration, field string) (time.Duration, *apperr.Error) {
	if value == 0 {
		return fallback, nil
	}
	duration := time.Duration(value) * time.Millisecond
	if duration < minimum || duration > maximum {
		return 0, apperr.Invalid("%s must be between %d and %d ms", field, minimum.Milliseconds(), maximum.Milliseconds())
	}
	return duration, nil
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

func newID() string {
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		return "sse_fallback"
	}
	return "sse_" + hex.EncodeToString(buffer)
}
