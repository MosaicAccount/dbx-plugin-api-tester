package httptool

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// OpenStream 是 SSE 的入口：它必须只等到响应头就返回，正文由调用方增量读。
// 这里用"服务端先发头、收到信号后才发正文"证明它没有偷偷 ReadAll。
func TestOpenStreamReturnsBeforeBody(t *testing.T) {
	released := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(released) }) }

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-released
		_, _ = io.WriteString(w, "data: hello\n\n")
	}))
	defer server.Close()
	defer release()

	started := time.Now()
	stream, failure := OpenStream(context.Background(), SendParams{URL: server.URL, TimeoutMs: 5000}, nil)
	if failure != nil {
		t.Fatalf("OpenStream failed: %s", failure.Message)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("OpenStream waited for the body (%v); it must return after headers", elapsed)
	}
	if stream.Status != http.StatusOK {
		t.Fatalf("unexpected status %d", stream.Status)
	}
	if stream.ContentType != "text/event-stream" {
		t.Fatalf("unexpected content type %q", stream.ContentType)
	}
	if stream.Request == nil || stream.Request.Method != http.MethodGet {
		t.Fatalf("request echo is missing: %#v", stream.Request)
	}

	release()
	result, failure := stream.Collect(context.Background(), defaultMaxBodyBytes)
	if failure != nil {
		t.Fatalf("Collect failed: %s", failure.Message)
	}
	if !strings.Contains(result.BodyText, "data: hello") {
		t.Fatalf("unexpected body %q", result.BodyText)
	}
	if result.ElapsedMs < 0 {
		t.Fatalf("unexpected elapsed %d", result.ElapsedMs)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close must be idempotent: %v", err)
	}
}

// 握手超时只约束到响应头，必须给出 timeout 分类，前端才能提示"检查地址/服务"。
func TestOpenStreamTimesOutWaitingForHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(400 * time.Millisecond):
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	_, failure := OpenStream(context.Background(), SendParams{URL: server.URL, TimeoutMs: 50}, nil)
	if failure == nil {
		t.Fatal("expected a handshake timeout")
	}
	if failure.Kind != apperr.KindTimeout {
		t.Fatalf("expected timeout kind, got %q (%s)", failure.Kind, failure.Message)
	}
}

// 关键语义：TimeoutMs 不能变成整条流的寿命。响应头到了之后，正文可以继续读。
func TestOpenStreamBodyOutlivesHandshakeTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(w, "data: late\n\n")
	}))
	defer server.Close()

	stream, failure := OpenStream(context.Background(), SendParams{URL: server.URL, TimeoutMs: 50}, nil)
	if failure != nil {
		t.Fatalf("OpenStream failed: %s", failure.Message)
	}
	defer stream.Close()

	result, failure := stream.Collect(context.Background(), defaultMaxBodyBytes)
	if failure != nil {
		t.Fatalf("Collect failed after the handshake timeout elapsed: %s", failure.Message)
	}
	if !strings.Contains(result.BodyText, "data: late") {
		t.Fatalf("unexpected body %q", result.BodyText)
	}
}

// 请求参数必须和 Send 走同一套组装：方法、自定义头、正文回显都要在。
func TestOpenStreamKeepsRequestEcho(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %s", r.Method)
		}
		if got := r.Header.Get("X-Trace"); got != "abc" {
			t.Errorf("custom header missing: %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "payload" {
			t.Errorf("unexpected request body %q", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()

	stream, failure := OpenStream(context.Background(), SendParams{
		Method:    http.MethodPost,
		URL:       server.URL,
		Headers:   []values.KeyValue{{Name: "X-Trace", Value: "abc"}},
		BodyText:  "payload",
		TimeoutMs: 5000,
	}, nil)
	if failure != nil {
		t.Fatalf("OpenStream failed: %s", failure.Message)
	}
	defer stream.Close()

	if stream.Request == nil || stream.Request.Method != http.MethodPost {
		t.Fatalf("unexpected request echo %#v", stream.Request)
	}
	if stream.Request.Body == nil || stream.Request.Body.Size != int64(len("payload")) {
		t.Fatalf("unexpected sent body %#v", stream.Request.Body)
	}

	result, failure := stream.Collect(context.Background(), defaultMaxBodyBytes)
	if failure != nil {
		t.Fatalf("Collect failed: %s", failure.Message)
	}
	if result.URL != server.URL {
		t.Fatalf("unexpected url %q", result.URL)
	}
	if result.BodyKind != "text" || !strings.Contains(result.BodyText, `"ok":true`) {
		t.Fatalf("unexpected response %#v", result)
	}
}

// 非事件流（这里是 401 + JSON）要能降级成普通响应：状态码、头、正文都保留，
// 用户在界面上才能直接看到 401 的原因，而不是"连上了但没事件"。
func TestOpenStreamCollectsFallbackResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"token expired"}`)
	}))
	defer server.Close()

	stream, failure := OpenStream(context.Background(), SendParams{URL: server.URL, TimeoutMs: 5000}, nil)
	if failure != nil {
		t.Fatalf("OpenStream failed: %s", failure.Message)
	}
	defer stream.Close()

	if stream.Status != http.StatusUnauthorized {
		t.Fatalf("unexpected status %d", stream.Status)
	}
	result, failure := stream.Collect(context.Background(), defaultMaxBodyBytes)
	if failure != nil {
		t.Fatalf("Collect failed: %s", failure.Message)
	}
	if result.Status != http.StatusUnauthorized {
		t.Fatalf("unexpected collected status %d", result.Status)
	}
	if !strings.Contains(result.BodyText, "token expired") {
		t.Fatalf("unexpected body %q", result.BodyText)
	}
}

// 同一份 prepare 必须让 Send 保持原有行为：这里只做一次最小回归，
// 避免以后把流式超时语义误带到一次性请求上。
func TestSendStillAppliesWholeRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-time.After(400 * time.Millisecond):
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, "late body")
	}))
	defer server.Close()

	_, failure := Send(context.Background(), SendParams{URL: server.URL, TimeoutMs: 50})
	if failure == nil {
		t.Fatal("expected Send to time out on the whole request")
	}
	if failure.Kind != apperr.KindTimeout {
		t.Fatalf("expected timeout kind, got %q (%s)", failure.Kind, failure.Message)
	}
}
