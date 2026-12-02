package streamq

import (
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestDrainKeepsOrderAndLimits(t *testing.T) {
	queue := New[string](10, 1024)
	queue.Push("a", 1)
	queue.Push("b", 1)
	queue.Push("c", 1)

	if got := queue.Drain(2, 1024); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("unexpected drain %#v", got)
	}
	if got := queue.Drain(2, 1024); !reflect.DeepEqual(got, []string{"c"}) {
		t.Fatalf("unexpected drain %#v", got)
	}
	if got := queue.Drain(2, 1024); got != nil {
		t.Fatalf("empty queue must return nil, got %#v", got)
	}
}

func TestPushEvictsOldestItem(t *testing.T) {
	queue := New[int](2, 1024)
	queue.Push(1, 1)
	queue.Push(2, 1)
	queue.Push(3, 1)

	if got := queue.Drain(10, 1024); !reflect.DeepEqual(got, []int{2, 3}) {
		t.Fatalf("unexpected queue after item overflow: %#v", got)
	}
	if queue.Dropped() != 1 {
		t.Fatalf("dropped = %d, want 1", queue.Dropped())
	}
}

func TestPushEvictsOldestByBytes(t *testing.T) {
	queue := New[string](10, 5)
	queue.Push("aa", 2)
	queue.Push("bb", 2)
	queue.Push("cc", 2)

	// 5 字节上限放不下三条 2 字节消息，最旧的一条被丢掉。
	if got := queue.Drain(10, 5); !reflect.DeepEqual(got, []string{"bb", "cc"}) {
		t.Fatalf("unexpected queue after byte overflow: %#v", got)
	}
	if queue.Dropped() != 1 {
		t.Fatalf("dropped = %d, want 1", queue.Dropped())
	}
}

// 单条消息超过字节上限时必须照样取走，否则 wait 会永远卡住。
func TestDrainReturnsOversizedItem(t *testing.T) {
	queue := New[string](10, 10)
	queue.Push("oversized", 100)

	if got := queue.Drain(1, 10); len(got) != 1 || got[0] != "oversized" {
		t.Fatalf("unexpected drain %#v", got)
	}
}

func TestCloseKeepsBufferedItems(t *testing.T) {
	queue := New[int](10, 10)
	queue.Push(1, 1)
	queue.Close()
	queue.Push(2, 1)

	if got := queue.Drain(10, 10); !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("unexpected drain after close %#v", got)
	}
	if !queue.Empty() {
		t.Fatal("queue must be empty after draining")
	}
}

func TestNotifySignalsOnPushAndClose(t *testing.T) {
	queue := New[int](10, 10)
	queue.Push(1, 1)
	select {
	case <-queue.Notify():
	default:
		t.Fatal("push must signal Notify")
	}

	queue.Close()
	select {
	case <-queue.Notify():
	default:
		t.Fatal("close must signal Notify")
	}
}

// Pause 策略下并发 push 与调整超时不能有 data race（P3-3）。
//
// 生产路径只读构造时写入的默认值，但 SetPushTimeout 是给单测用的；pushBlocking
// 若在入口无锁读 q.timeout，就与持锁写的 SetPushTimeout 构成 data race。
// 这里让写方与调超时的协程同时跑，配合 -race 覆盖该路径。
func TestPushTimeoutConcurrentWithSet(t *testing.T) {
	queue := NewWithPolicy[int](1, 1, Pause)
	// 队列先塞满，让后续 push 走等待分支。
	queue.Push(0, 1)

	var wg sync.WaitGroup
	wg.Add(2)
	start := make(chan struct{})

	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 2000; i++ {
			queue.SetPushTimeout(time.Duration(i%5+1) * time.Millisecond)
		}
	}()

	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 2000; i++ {
			// 每次 push 都会等满超时后放弃；期间 drain 一次腾出空间，覆盖成功分支。
			queue.Push(i+1, 1)
			queue.Drain(1, 1)
		}
	}()

	close(start)
	wg.Wait()
}
