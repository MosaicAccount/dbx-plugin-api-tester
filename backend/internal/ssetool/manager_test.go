package ssetool

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/httptool"
)

// sseServer 起一个发完固定内容就关闭的 SSE 服务端。
func sseServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
		w.(http.Flusher).Flush()
	}))
}

// blockingServer 保持连接直到客户端断开，用来验证终止、空闲、超时。
func blockingServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
}

// adoptStream 模拟 http/send 的路径：先拿到响应头，再交给会话接管。
func adoptStream(t *testing.T, manager *Manager, url string, idleMs, maxMs int) (*session, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stream, failure := httptool.OpenStream(ctx, httptool.SendParams{URL: url, TimeoutMs: 5000}, nil)
	if failure != nil {
		cancel()
		t.Fatalf("OpenStream failed: %s", failure.Message)
	}
	adopted, failure := manager.Adopt(stream, cancel, AdoptParams{IdleTimeoutMs: idleMs, MaxDurationMs: maxMs})
	if failure != nil {
		_ = stream.Close()
		cancel()
		t.Fatalf("Adopt failed: %s", failure.Message)
	}
	return sessionOf(t, manager, adopted.StreamID), adopted.StreamID
}

func sessionOf(t *testing.T, manager *Manager, id string) *session {
	t.Helper()
	manager.mu.Lock()
	defer manager.mu.Unlock()
	current := manager.sessions[id]
	if current == nil {
		t.Fatalf("session %q is not registered", id)
	}
	return current
}

func reasonOf(current *session) string {
	current.mu.Lock()
	defer current.mu.Unlock()
	return current.reason
}

// 完整链路：接管后 wait 增量收到事件，EOF 后给出 ended + reason。
func TestAdoptWaitAndEOF(t *testing.T) {
	server := sseServer(t, "event: delta\nid: 1\ndata: hello\n\ndata: world\n\n")
	defer server.Close()

	manager := NewManager()
	defer manager.CloseAll()

	_, streamID := adoptStream(t, manager, server.URL, 0, 0)

	events := make([]Event, 0, 2)
	var ended *WaitResult
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		batch, failure := manager.Wait(WaitParams{StreamID: streamID, WaitMs: 5000})
		if failure != nil {
			t.Fatalf("Wait failed: %s", failure.Message)
		}
		events = append(events, batch.Events...)
		if batch.Ended {
			ended = batch
			break
		}
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d (%#v)", len(events), events)
	}
	if events[0].Seq != 1 || events[0].Type != "delta" || events[0].ID != "1" || events[0].Data != "hello" {
		t.Fatalf("unexpected first event %#v", events[0])
	}
	if events[1].Seq != 2 || events[1].Type != "message" || events[1].ID != "1" || events[1].Data != "world" {
		t.Fatalf("unexpected second event %#v", events[1])
	}
	if events[0].Retry != -1 {
		t.Fatalf("retry should be -1 when absent, got %d", events[0].Retry)
	}
	if ended == nil || ended.Reason != ReasonEOF {
		t.Fatalf("unexpected end %#v", ended)
	}
}

// 用户终止必须给出 closed，并且唤醒正在等待的 wait。
func TestCloseReportsClosed(t *testing.T) {
	server := blockingServer(t)
	defer server.Close()

	manager := NewManager()
	defer manager.CloseAll()

	current, streamID := adoptStream(t, manager, server.URL, 0, 0)

	if failure := manager.Close(CloseParams{StreamID: streamID}); failure != nil {
		t.Fatalf("Close failed: %s", failure.Message)
	}
	select {
	case <-current.done:
	case <-time.After(2 * time.Second):
		t.Fatal("close did not finish the session")
	}
	if reason := reasonOf(current); reason != ReasonClosed {
		t.Fatalf("unexpected reason %q", reason)
	}
}

// 空闲回收要给 idle，并带上实际时限，前端才能写出"3 分钟没有事件"这句提示。
func TestReapReportsIdle(t *testing.T) {
	server := blockingServer(t)
	defer server.Close()

	base := time.Now()
	manager := NewManager()
	defer manager.CloseAll()
	manager.now = func() time.Time { return base }

	current, _ := adoptStream(t, manager, server.URL, 60000, 0)

	manager.now = func() time.Time { return base.Add(2 * time.Minute) }
	manager.reap()

	if reason := reasonOf(current); reason != ReasonIdle {
		t.Fatalf("unexpected reason %q", reason)
	}
	current.mu.Lock()
	limit := current.limit
	current.mu.Unlock()
	if limit != time.Minute {
		t.Fatalf("unexpected idle limit %v", limit)
	}
}

func TestReapReportsExpired(t *testing.T) {
	server := blockingServer(t)
	defer server.Close()

	base := time.Now()
	manager := NewManager()
	defer manager.CloseAll()
	manager.now = func() time.Time { return base }

	// 空闲上限拉满，避免空闲先命中；最长时长压到 1 分钟。
	current, _ := adoptStream(t, manager, server.URL, 900000, 60000)

	manager.now = func() time.Time { return base.Add(2 * time.Minute) }
	manager.reap()

	if reason := reasonOf(current); reason != ReasonExpired {
		t.Fatalf("unexpected reason %q", reason)
	}
}

func TestAdoptRejectsTooManyStreams(t *testing.T) {
	server := blockingServer(t)
	defer server.Close()

	manager := NewManager()
	defer manager.CloseAll()

	_, firstID := adoptStream(t, manager, server.URL, 0, 0)
	adoptStream(t, manager, server.URL, 0, 0)

	ctx, cancel := context.WithCancel(context.Background())
	stream, failure := httptool.OpenStream(ctx, httptool.SendParams{URL: server.URL, TimeoutMs: 5000}, nil)
	if failure != nil {
		cancel()
		t.Fatalf("OpenStream failed: %s", failure.Message)
	}
	_, failure = manager.Adopt(stream, cancel, AdoptParams{})
	if failure == nil {
		t.Fatal("expected the third stream to be rejected")
	}
	if failure.Code != apperr.CodeInvalidParams {
		t.Fatalf("unexpected code %d", failure.Code)
	}
	_ = stream.Close()
	cancel()

	// 关掉一条之后名额要能立刻回收。
	if closeFailure := manager.Close(CloseParams{StreamID: firstID}); closeFailure != nil {
		t.Fatalf("Close failed: %s", closeFailure.Message)
	}
	adoptStream(t, manager, server.URL, 0, 0)
}

func TestIsEventStream(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		contentType string
		want        bool
	}{
		{"plain", 200, "text/event-stream", true},
		{"with charset", 200, "text/event-stream; charset=utf-8", true},
		{"case insensitive", 200, "TEXT/EVENT-STREAM", true},
		{"json", 200, "application/json", false},
		{"error page", 401, "text/event-stream", false},
		{"empty", 200, "", false},
	}
	for _, item := range cases {
		stream := &httptool.StreamResponse{Status: item.status, ContentType: item.contentType}
		if got := IsEventStream(stream); got != item.want {
			t.Fatalf("%s: IsEventStream = %v, want %v", item.name, got, item.want)
		}
	}
}
