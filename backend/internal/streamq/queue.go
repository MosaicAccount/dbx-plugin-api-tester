// Package streamq 是有界消息队列：会话的读协程写，RPC 的 wait 读。
//
// 抽出来的理由只有一条：gRPC 流与 SSE 对溢出的处理必须一致——条数与字节双上限、
// 超限丢最旧、丢弃条数上屏。复制一份迟早会在"丢哪一头"上漂移，而这类漂移在
// 调试工具里表现为"事件莫名少了几条"，最难排查。
package streamq

import "sync"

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
	notify   chan struct{}
}

// New 构造队列。上限必须为正数：0 会让第一条消息就被丢掉，没有合理语义。
func New[T any](maxItems, maxBytes int) *Queue[T] {
	if maxItems < 1 {
		maxItems = 1
	}
	if maxBytes < 1 {
		maxBytes = 1
	}
	return &Queue[T]{
		maxItems: maxItems,
		maxBytes: maxBytes,
		notify:   make(chan struct{}, 1),
	}
}

// Push 入队；超过任一上限时丢最旧的消息并累加 Dropped。
func (q *Queue[T]) Push(value T, size int) {
	if size < 0 {
		size = 0
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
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
	return out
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
	q.mu.Unlock()
	q.signal()
}

func (q *Queue[T]) signal() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}
