// Package streamq 是有界消息队列：会话的读协程写，RPC 的 wait 读。
//
// 抽出来的理由只有一条：几种长连接对溢出的处理必须一致——条数与字节双上限、
// 丢弃条数上屏。复制一份迟早会在"丢哪一头"上漂移，而这类漂移在调试工具里
// 表现为"事件莫名少了几条"，最难排查。
//
// 溢出策略有两个：
//   - DropOldest：满了丢最旧的一条（gRPC 流与 SSE）。它们的数据是"事件流"，
//     少一条只是少看一帧。
//   - Pause：满了让写方等 drain（WebSocket）。WS 的消息可能承载请求/响应关联，
//     丢一帧等于把语义弄坏，宁可暂停读取 socket，等界面取走再继续。
package streamq

import (
	"sync"
	"time"
)

// Policy 决定队列写满时怎么处理。
type Policy int

const (
	// DropOldest 丢最旧的一条，并累加 Dropped。
	DropOldest Policy = iota
	// Pause 让写方等待读取；等待超过 pushTimeout 仍满则放弃写入并返回 false。
	Pause
)

// DefaultPushTimeout 是 Pause 策略下写方最多等待的时间。
//
// 取值必须明显小于常见的 ping/pong 超时（30–60 秒）：暂停期间不读 socket，
// 控制帧也不会被处理，等太久会被对端判成死连接。
const DefaultPushTimeout = 5 * time.Second

type item[T any] struct {
	value T
	size  int
}

// Queue 是条数 + 字节双上限的 FIFO 队列。
//
// size 由调用方给：JSON 与 SSE 事件的计费口径不同，队列不替它们决定。
type Queue[T any] struct {
	mu       sync.Mutex
	items    []item[T]
	bytes    int
	dropped  int
	maxItems int
	maxBytes int
	closed   bool
	policy   Policy
	timeout  time.Duration
	notify   chan struct{}
	// space 在有消息被取走或队列关闭时收到一次信号，供 Pause 策略的写方醒来。
	space chan struct{}
}

// New 构造队列。上限必须为正数：0 会让第一条消息就被丢掉，没有合理语义。
//
// 默认沿用 DropOldest，保持 gRPC / SSE 的既有行为。
func New[T any](maxItems, maxBytes int) *Queue[T] {
	return NewWithPolicy[T](maxItems, maxBytes, DropOldest)
}

// NewWithPolicy 构造带溢出策略的队列。
func NewWithPolicy[T any](maxItems, maxBytes int, policy Policy) *Queue[T] {
	if maxItems < 1 {
		maxItems = 1
	}
	if maxBytes < 1 {
		maxBytes = 1
	}
	return &Queue[T]{
		maxItems: maxItems,
		maxBytes: maxBytes,
		policy:   policy,
		timeout:  DefaultPushTimeout,
		notify:   make(chan struct{}, 1),
		space:    make(chan struct{}, 1),
	}
}

// Push 入队。
//
// DropOldest 下永远成功（除非队列已关闭）；Pause 下写满时会阻塞，超过
// 等待上限放弃并返回 false，调用方据此把会话按"接收溢出"收尾。
func (q *Queue[T]) Push(value T, size int) bool {
	if size < 0 {
		size = 0
	}

	if q.policy == Pause {
		return q.pushBlocking(value, size)
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	q.items = append(q.items, item[T]{value: value, size: size})
	q.bytes += size
	// 至少保留最先入队的一条：单条就超过字节上限时，丢掉它等于静默吞消息，
	// 而调用方的单条上限本来就受控（SSE 单事件 ≤ 1 MB），不会因此无界增长。
	for (len(q.items) > q.maxItems || q.bytes > q.maxBytes) && len(q.items) > 1 {
		q.bytes -= q.items[0].size
		q.items = q.items[1:]
		q.dropped++
	}
	q.mu.Unlock()

	q.signal()
	return true
}

// pushBlocking 是 Pause 策略的实现：写满时等读取，等不到就让调用方收尾。
func (q *Queue[T]) pushBlocking(value T, size int) bool {
	// 超时只在入口取一次副本：SetPushTimeout 是给单测用的，持锁写；这里若在循环里
	// 反复读 q.timeout 就是无锁读，-race 会报。
	q.mu.Lock()
	timeout := q.timeout
	q.mu.Unlock()
	deadline := time.Now().Add(timeout)
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return false
		}
		// 空队列允许入队一条超限消息：否则一条比字节上限还大的消息会把
		// 读协程永久卡在这里，而单条大小本来就在调用方的限制之内。
		if len(q.items) < q.maxItems && (q.bytes+size <= q.maxBytes || len(q.items) == 0) {
			q.items = append(q.items, item[T]{value: value, size: size})
			q.bytes += size
			q.mu.Unlock()
			q.signal()
			return true
		}
		q.mu.Unlock()

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		timer := time.NewTimer(remaining)
		select {
		case <-q.space:
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
			return false
		}
	}
}

// Drain 取走最多 maxItems 条、最多 maxBytes 字节；至少返回一条（单条超限时），
// 否则队列会永远卡在一条取不走的消息上。
func (q *Queue[T]) Drain(maxItems, maxBytes int) []T {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	if maxItems < 1 {
		maxItems = 1
	}
	if maxBytes < 1 {
		maxBytes = 1
	}

	count := 0
	bytes := 0
	for count < len(q.items) && count < maxItems {
		size := q.items[count].size
		if count > 0 && bytes+size > maxBytes {
			break
		}
		bytes += size
		count++
	}

	out := make([]T, count)
	for index := 0; index < count; index++ {
		out[index] = q.items[index].value
	}
	q.items = q.items[count:]
	q.bytes -= bytes
	// 队列腾出空间后唤醒等着的写方（Pause 策略）。放在锁内信号，
	// 保证"腾空间"与"等空间"之间不会漏掉一次唤醒。
	q.signalSpaceLocked()
	return out
}

// SetPushTimeout 调整 Pause 策略下写方的等待上限；非正值忽略。
//
// 生产路径用 DefaultPushTimeout；单测要把它缩短到毫秒级才能覆盖"溢出断开"。
func (q *Queue[T]) SetPushTimeout(timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	q.mu.Lock()
	q.timeout = timeout
	q.mu.Unlock()
}

// Notify 在入队或关闭时收到一次信号；调用方拿它做阻塞等待。
func (q *Queue[T]) Notify() <-chan struct{} { return q.notify }

// Dropped 返回因溢出丢掉的消息数，供界面提示"有数据没送达"。
func (q *Queue[T]) Dropped() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dropped
}

// Empty 报告队列是否已空。
func (q *Queue[T]) Empty() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items) == 0
}

// Close 之后 Push 变为空操作；已有消息仍可 Drain，避免结束瞬间丢尾巴。
func (q *Queue[T]) Close() {
	q.mu.Lock()
	q.closed = true
	q.signalSpaceLocked()
	q.mu.Unlock()
	q.signal()
}

func (q *Queue[T]) signal() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// signalSpaceLocked 唤醒一个等待空间的写方；调用方必须持有 q.mu。
func (q *Queue[T]) signalSpaceLocked() {
	select {
	case q.space <- struct{}{}:
	default:
	}
}
