package wstool

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/streamq"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// ---------------------------------------------------------------------------
// 测试辅助
// ---------------------------------------------------------------------------

// wsServer 启动一个只服务 WebSocket 的本地服务，返回 ws:// 地址。
func wsServer(t *testing.T, handler func(*websocket.Conn, *http.Request)) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 测试服务端不校验 Origin：用例要验证"Origin 可以由用户覆盖"。
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		handler(conn, r)
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

// echoHandler 把收到的每一帧原样写回；连接关闭时返回。
func echoHandler(conn *websocket.Conn, _ *http.Request) {
	for {
		messageType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if err := conn.WriteMessage(messageType, data); err != nil {
			return
		}
	}
}

func openTestSession(t *testing.T, manager *Manager, url string, mutate func(*OpenParams)) *OpenResult {
	t.Helper()
	params := OpenParams{URL: url, TimeoutMs: 5000, IdleTimeoutMs: 60000, MaxDurationMs: 600000}
	if mutate != nil {
		mutate(&params)
	}
	result, failure := manager.Open(context.Background(), params, func() {})
	if failure != nil {
		t.Fatalf("open failed: %v", failure)
	}
	return result
}

// waitFor 反复 wait，直到拿到 want 条消息或会话结束。
func waitFor(t *testing.T, manager *Manager, id string, want int) *WaitResult {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last *WaitResult
	for time.Now().Before(deadline) {
		result, failure := manager.Wait(WaitParams{StreamID: id, WaitMs: 5000})
		if failure != nil {
			t.Fatalf("wait failed: %v", failure)
		}
		last = result
		if len(result.Messages) >= want || result.Ended {
			return result
		}
	}
	t.Fatalf("timed out waiting for %d messages, last=%+v", want, last)
	return nil
}

func waitEnded(t *testing.T, manager *Manager, id string) *WaitResult {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		result, failure := manager.Wait(WaitParams{StreamID: id, WaitMs: 5000})
		if failure != nil {
			t.Fatalf("wait failed: %v", failure)
		}
		if result.Ended {
			return result
		}
	}
	t.Fatal("session did not end in time")
	return nil
}

// dialTestConn 打开一条裸 WebSocket 连接，供直接构造 session 的用例使用。
func dialTestConn(t *testing.T, handler func(*websocket.Conn, *http.Request)) (*websocket.Conn, string) {
	t.Helper()
	url := wsServer(t, handler)
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, url
}

// testSession 用真实的连接组装一个 session（跳过 Manager，便于把时间窗口压到毫秒级）。
func testSession(t *testing.T, conn *websocket.Conn, mutate func(*session)) *session {
	t.Helper()
	now := time.Now()
	current := &session{
		id:           "ws_test",
		conn:         conn,
		queue:        streamq.NewWithPolicy[Message](maxQueueEvents, maxQueueBytes, streamq.Pause),
		now:          time.Now,
		started:      now,
		lastActive:   now,
		idleTimeout:  time.Minute,
		maxDuration:  time.Hour,
		pingInterval: 0,
		readIdle:     time.Second,
		done:         make(chan struct{}),
		readDone:     make(chan struct{}),
		state:        stateOpen,
	}
	if mutate != nil {
		mutate(current)
	}
	return current
}

func waitClosed(t *testing.T, done <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s did not finish in time", label)
	}
}

// ---------------------------------------------------------------------------
// 收发
// ---------------------------------------------------------------------------

func TestTextEchoKeepsSequence(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	opened := openTestSession(t, manager, wsServer(t, echoHandler), nil)
	defer manager.Close(CloseParams{StreamID: opened.StreamID})

	if opened.Status != 101 || opened.StatusText == "" {
		t.Fatalf("unexpected handshake result: %+v", opened)
	}

	for index, text := range []string{"hello", "world"} {
		sent, failure := manager.Send(SendParams{StreamID: opened.StreamID, Kind: KindText, Text: text})
		if failure != nil {
			t.Fatalf("send failed: %v", failure)
		}
		if sent.OutSeq != index+1 {
			t.Fatalf("outSeq should increase from 1, got %d", sent.OutSeq)
		}
		result := waitFor(t, manager, opened.StreamID, 1)
		message := result.Messages[0]
		if message.Seq != index+1 {
			t.Fatalf("inSeq should increase from 1, got %d", message.Seq)
		}
		if message.Direction != DirectionIn || message.Kind != KindText || message.Text != text {
			t.Fatalf("unexpected message: %+v", message)
		}
		if message.Bytes != len(text) {
			t.Fatalf("unexpected byte count %d", message.Bytes)
		}
	}
}

func TestBinaryMessageOnlyReportsSize(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	payload := []byte{0, 1, 2, 3, 4, 5, 6, 7}
	opened := openTestSession(t, manager, wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		_ = conn.WriteMessage(websocket.BinaryMessage, payload)
		<-time.After(200 * time.Millisecond)
	}), nil)
	defer manager.Close(CloseParams{StreamID: opened.StreamID})

	result := waitFor(t, manager, opened.StreamID, 1)
	message := result.Messages[0]
	if message.Kind != KindBinary || message.Bytes != len(payload) || message.Text != "" {
		t.Fatalf("unexpected binary message: %+v", message)
	}
}

func TestCustomHandshakeHeadersReachServer(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	received := make(chan http.Header, 1)
	url := wsServer(t, func(conn *websocket.Conn, r *http.Request) {
		received <- r.Header.Clone()
		_ = conn.WriteMessage(websocket.TextMessage, []byte("ok"))
		<-time.After(200 * time.Millisecond)
	})

	opened := openTestSession(t, manager, url, func(params *OpenParams) {
		params.Headers = []values.KeyValue{
			{Name: "X-Debug-Token", Value: "abc123"},
			{Name: "Origin", Value: "https://example.com"},
		}
	})
	defer manager.Close(CloseParams{StreamID: opened.StreamID})

	select {
	case header := <-received:
		if header.Get("X-Debug-Token") != "abc123" {
			t.Fatalf("custom header missing, got %v", header)
		}
		if header.Get("Origin") != "https://example.com" {
			t.Fatalf("origin override missing, got %q", header.Get("Origin"))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive the handshake")
	}
}

// ---------------------------------------------------------------------------
// 子协议
// ---------------------------------------------------------------------------

func TestSubprotocolNegotiation(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{Subprotocols: []string{"v12.stomp"}}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		<-time.After(200 * time.Millisecond)
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	opened := openTestSession(t, manager, url, func(params *OpenParams) {
		params.Subprotocols = []string{"v12.stomp", "v11.stomp"}
	})
	defer manager.Close(CloseParams{StreamID: opened.StreamID})

	if opened.Subprotocol != "v12.stomp" {
		t.Fatalf("unexpected subprotocol %q", opened.Subprotocol)
	}
}

func TestSubprotocolNotSelected(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	opened := openTestSession(t, manager, wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		<-time.After(200 * time.Millisecond)
	}), func(params *OpenParams) {
		params.Subprotocols = []string{"v12.stomp"}
	})
	defer manager.Close(CloseParams{StreamID: opened.StreamID})

	if opened.Subprotocol != "" {
		t.Fatalf("expected no subprotocol, got %q", opened.Subprotocol)
	}
}

// 服务端选了没请求过的子协议：按协议错误拒绝，不能让界面显示一个假的协商结果。
func TestSubprotocolNotRequestedIsRejected(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// gorilla 的 Upgrader 不会允许回一个没协商过的子协议，这里手写 101 响应。
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		conn, buffer, err := hijacker.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(buffer,
			"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\nSec-WebSocket-Protocol: unrequested.v9\r\n\r\n",
			acceptKey(r.Header.Get("Sec-WebSocket-Key")),
		)
		_ = buffer.Flush()
		_, _ = conn.Read(make([]byte, 128))
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	_, failure := manager.Open(context.Background(), OpenParams{
		URL:          url,
		Subprotocols: []string{"v12.stomp"},
		TimeoutMs:    5000,
	}, func() {})
	if failure == nil {
		t.Fatal("expected the open to fail")
	}
	if failure.Kind != apperr.KindProtocol {
		t.Fatalf("expected protocol kind, got %q (%s)", failure.Kind, failure.Message)
	}
}

// ---------------------------------------------------------------------------
// 握手失败
// ---------------------------------------------------------------------------

func TestHandshakeAuthFailureCarriesResponseDetails(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Reason", "expired-token")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"token expired"}`))
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	_, failure := manager.Open(context.Background(), OpenParams{URL: url, TimeoutMs: 5000}, func() {})
	if failure == nil {
		t.Fatal("expected the handshake to fail")
	}
	if failure.Kind != apperr.KindAuth {
		t.Fatalf("expected auth kind, got %q", failure.Kind)
	}
	data := failure.Data()
	if data["status"] != http.StatusUnauthorized {
		t.Fatalf("expected status 401 in details, got %v", data["status"])
	}
	preview, _ := data["bodyPreview"].(string)
	if !strings.Contains(preview, "token expired") {
		t.Fatalf("expected body preview, got %q", preview)
	}
	if _, ok := data["headers"]; !ok {
		t.Fatal("expected response headers in details")
	}
}

func TestHandshakeUpgradeRejectionIsProtocolError(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte("upgrade required"))
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	_, failure := manager.Open(context.Background(), OpenParams{URL: url, TimeoutMs: 5000}, func() {})
	if failure == nil {
		t.Fatal("expected the handshake to fail")
	}
	if failure.Kind != apperr.KindProtocol {
		t.Fatalf("expected protocol kind, got %q (%s)", failure.Kind, failure.Message)
	}
	if failure.Data()["status"] != http.StatusUpgradeRequired {
		t.Fatalf("expected status 426, got %v", failure.Data()["status"])
	}
}

func TestHandshakeTimeoutIsClassified(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	started := time.Now()
	_, failure := manager.Open(context.Background(), OpenParams{URL: url, TimeoutMs: 200}, func() {})
	if failure == nil {
		t.Fatal("expected the handshake to time out")
	}
	if failure.Kind != apperr.KindTimeout {
		t.Fatalf("expected timeout kind, got %q (%s)", failure.Kind, failure.Message)
	}
	if elapsed := time.Since(started); elapsed > 1500*time.Millisecond {
		t.Fatalf("timeout was not enforced, waited %s", elapsed)
	}
}

// ---------------------------------------------------------------------------
// 关闭语义
// ---------------------------------------------------------------------------

func TestPeerCloseReportsCodeAndCleanFlag(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	url := wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		_ = conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "server restart"),
			time.Now().Add(time.Second),
		)
		<-time.After(100 * time.Millisecond)
	})
	opened := openTestSession(t, manager, url, nil)

	result := waitEnded(t, manager, opened.StreamID)
	if result.Reason != ReasonPeerClosed {
		t.Fatalf("unexpected reason %q", result.Reason)
	}
	if result.Close == nil {
		t.Fatal("expected close info")
	}
	if result.Close.Code != websocket.CloseGoingAway || !result.Close.Clean {
		t.Fatalf("unexpected close info %+v", result.Close)
	}
	if result.Close.Reason != "server restart" {
		t.Fatalf("unexpected close reason %q", result.Close.Reason)
	}
}

func TestAbnormalDisconnectReports1006(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	url := wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		// 不写关闭帧，直接掐断 TCP：客户端应看到 1006。
		_ = conn.NetConn().Close()
	})
	opened := openTestSession(t, manager, url, nil)

	result := waitEnded(t, manager, opened.StreamID)
	if result.Reason != ReasonPeerClosed {
		t.Fatalf("unexpected reason %q", result.Reason)
	}
	if result.Kind != string(apperr.KindConnection) {
		t.Fatalf("expected connection kind, got %q", result.Kind)
	}
	if result.Close == nil || result.Close.Code != websocket.CloseAbnormalClosure || result.Close.Clean {
		t.Fatalf("unexpected close info %+v", result.Close)
	}
}

func TestUserCloseSendsFrameAndEndsSession(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	observed := make(chan int, 1)
	url := wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				var closeError *websocket.CloseError
				if ok := errors.As(err, &closeError); ok {
					observed <- closeError.Code
				} else {
					observed <- 0
				}
				return
			}
		}
	})
	opened := openTestSession(t, manager, url, nil)

	if failure := manager.Close(CloseParams{StreamID: opened.StreamID, Code: 1000, Reason: "done"}); failure != nil {
		t.Fatalf("close failed: %v", failure)
	}
	result := waitEnded(t, manager, opened.StreamID)
	if result.Reason != ReasonClosed {
		t.Fatalf("unexpected reason %q", result.Reason)
	}
	if result.Close == nil || result.Close.Code != websocket.CloseNormalClosure || !result.Close.Clean {
		t.Fatalf("unexpected close info %+v", result.Close)
	}
	select {
	case code := <-observed:
		if code != websocket.CloseNormalClosure {
			t.Fatalf("server observed close code %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not observe the close frame")
	}

	// 幂等：重复关闭与未知会话都不报错。
	if failure := manager.Close(CloseParams{StreamID: opened.StreamID}); failure != nil {
		t.Fatalf("second close should succeed: %v", failure)
	}
	if failure := manager.Close(CloseParams{StreamID: "ws_missing"}); failure != nil {
		t.Fatalf("unknown session close should succeed: %v", failure)
	}
}

func TestMessageOverLimitClosesWith1009(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	url := wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		_ = conn.WriteMessage(websocket.BinaryMessage, make([]byte, maxMessageBytes+1024))
		<-time.After(300 * time.Millisecond)
	})
	opened := openTestSession(t, manager, url, nil)

	result := waitEnded(t, manager, opened.StreamID)
	if result.Reason != ReasonReadError {
		t.Fatalf("unexpected reason %q", result.Reason)
	}
	if result.Kind != string(apperr.KindProtocol) {
		t.Fatalf("expected protocol kind, got %q (%s)", result.Kind, result.Message)
	}
	if result.Close == nil || result.Close.Code != websocket.CloseMessageTooBig {
		t.Fatalf("unexpected close info %+v", result.Close)
	}
}

// ---------------------------------------------------------------------------
// 心跳与背压
// ---------------------------------------------------------------------------

func TestHeartbeatTimeoutEndsSession(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	conn, _ := dialTestConn(t, func(conn *websocket.Conn, _ *http.Request) {
		// 既不读也不写：ping 得不到 pong，也没有任何业务消息 → 心跳超时。
		<-release
	})
	current := testSession(t, conn, func(s *session) {
		s.pingInterval = 20 * time.Millisecond
		s.readIdle = 80 * time.Millisecond
	})
	current.startReadLoop()
	current.startHeartbeat()

	waitClosed(t, current.done, "session")
	current.mu.Lock()
	reason := current.reason
	current.mu.Unlock()
	if reason != ReasonHeartbeat {
		t.Fatalf("expected heartbeat reason, got %q", reason)
	}
}

func TestBackpressureOverflowClosesWith1013(t *testing.T) {
	observed := make(chan int, 1)
	conn, _ := dialTestConn(t, func(conn *websocket.Conn, _ *http.Request) {
		for index := 0; index < 40; index++ {
			if err := conn.WriteMessage(websocket.TextMessage, []byte("flood")); err != nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		// 等客户端的关闭帧，记录关闭码。
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				var closeError *websocket.CloseError
				if errors.As(err, &closeError) {
					observed <- closeError.Code
				} else {
					observed <- 0
				}
				return
			}
		}
	})

	current := testSession(t, conn, func(s *session) {
		s.queue = streamq.NewWithPolicy[Message](1, 1024, streamq.Pause)
		s.queue.SetPushTimeout(50 * time.Millisecond)
		s.readIdle = 5 * time.Second
	})
	current.startReadLoop()

	// 不调用 wait：队列一直是满的，读协程暂停超时后按溢出收尾。
	waitClosed(t, current.done, "session")
	current.mu.Lock()
	reason := current.reason
	current.mu.Unlock()
	if reason != ReasonOverflow {
		t.Fatalf("expected overflow reason, got %q", reason)
	}
	select {
	case code := <-observed:
		if code != websocket.CloseTryAgainLater {
			t.Fatalf("expected 1013 close code, got %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not observe the close frame")
	}
}

// ---------------------------------------------------------------------------
// 会话回收
// ---------------------------------------------------------------------------

func TestReapClosesIdleSession(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	opened := openTestSession(t, manager, wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		<-time.After(500 * time.Millisecond)
	}), nil)
	current, failure := manager.get(opened.StreamID)
	if failure != nil {
		t.Fatalf("session missing: %v", failure)
	}

	// 把时钟拨到空闲上限之后，直接跑一次回收。
	base := time.Now()
	current.mu.Lock()
	current.idleTimeout = time.Second
	current.lastActive = base.Add(-2 * time.Second)
	current.mu.Unlock()
	manager.now = func() time.Time { return base }
	current.now = func() time.Time { return base }
	manager.reap()

	if !current.ended() {
		t.Fatal("expected the idle session to be reaped")
	}
	current.mu.Lock()
	reason, limit := current.reason, current.limit
	current.mu.Unlock()
	if reason != ReasonIdle || limit != time.Second {
		t.Fatalf("unexpected reap result reason=%q limit=%s", reason, limit)
	}
}

func TestReapClosesExpiredSession(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	opened := openTestSession(t, manager, wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		<-time.After(500 * time.Millisecond)
	}), func(params *OpenParams) {
		params.MaxDurationMs = 60000
	})
	current, failure := manager.get(opened.StreamID)
	if failure != nil {
		t.Fatalf("session missing: %v", failure)
	}

	base := time.Now()
	current.mu.Lock()
	current.started = base.Add(-2 * time.Minute)
	current.lastActive = base
	current.mu.Unlock()
	manager.now = func() time.Time { return base }
	current.now = func() time.Time { return base }
	manager.reap()

	if !current.ended() {
		t.Fatal("expected the expired session to be reaped")
	}
	current.mu.Lock()
	reason := current.reason
	current.mu.Unlock()
	if reason != ReasonExpired {
		t.Fatalf("unexpected reap reason %q", reason)
	}
}

func TestCloseAllDropsEverySession(t *testing.T) {
	manager := NewManager()
	first := openTestSession(t, manager, wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		<-time.After(500 * time.Millisecond)
	}), nil)
	second := openTestSession(t, manager, wsServer(t, func(conn *websocket.Conn, _ *http.Request) {
		<-time.After(500 * time.Millisecond)
	}), nil)

	manager.CloseAll()

	manager.mu.Lock()
	remaining := len(manager.sessions)
	manager.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected no sessions after CloseAll, got %d", remaining)
	}
	for _, id := range []string{first.StreamID, second.StreamID} {
		if _, failure := manager.Wait(WaitParams{StreamID: id, WaitMs: 5000}); failure == nil {
			t.Fatalf("session %s should be gone", id)
		}
	}
}

func TestConcurrentSessionLimit(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	holder := func(conn *websocket.Conn, _ *http.Request) { <-time.After(500 * time.Millisecond) }
	openTestSession(t, manager, wsServer(t, holder), nil)
	openTestSession(t, manager, wsServer(t, holder), nil)

	_, failure := manager.Open(context.Background(), OpenParams{
		URL:       wsServer(t, holder),
		TimeoutMs: 5000,
	}, func() {})
	if failure == nil {
		t.Fatal("expected the third session to be rejected")
	}
	if failure.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected invalid-params, got %d", failure.Code)
	}
}

// ---------------------------------------------------------------------------
// 参数校验
// ---------------------------------------------------------------------------

func TestOpenValidatesParams(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	cases := []struct {
		name   string
		params OpenParams
	}{
		{"empty url", OpenParams{}},
		{"http scheme", OpenParams{URL: "http://example.com/socket"}},
		{"unknown scheme", OpenParams{URL: "ftp://example.com/socket"}},
		{"missing host", OpenParams{URL: "ws:///socket"}},
		{"credentials", OpenParams{URL: "ws://user:pass@example.com/socket"}},
		{"bad header name", OpenParams{URL: "ws://example.com", Headers: []values.KeyValue{{Name: "Bad Header", Value: "x"}}}},
		{"bad header value", OpenParams{URL: "ws://example.com", Headers: []values.KeyValue{{Name: "X-Test", Value: "bad\nvalue"}}}},
		{"wire managed header", OpenParams{URL: "ws://example.com", Headers: []values.KeyValue{{Name: "Sec-WebSocket-Key", Value: "x"}}}},
		{"subprotocol header", OpenParams{URL: "ws://example.com", Headers: []values.KeyValue{{Name: "Sec-WebSocket-Protocol", Value: "chat"}}}},
		{"bad subprotocol", OpenParams{URL: "ws://example.com", Subprotocols: []string{"bad protocol"}}},
		{"bad idle timeout", OpenParams{URL: "ws://example.com", IdleTimeoutMs: 1000}},
		{"bad max duration", OpenParams{URL: "ws://example.com", MaxDurationMs: 1000}},
	}
	for _, item := range cases {
		_, failure := manager.Open(context.Background(), item.params, func() {})
		if failure == nil {
			t.Fatalf("%s: expected an error", item.name)
		}
		if failure.Code != apperr.CodeInvalidParams {
			t.Fatalf("%s: expected invalid-params, got %d (%s)", item.name, failure.Code, failure.Message)
		}
	}
}

func TestSendValidatesMessage(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	opened := openTestSession(t, manager, wsServer(t, echoHandler), nil)
	defer manager.Close(CloseParams{StreamID: opened.StreamID})

	cases := []struct {
		name string
		send SendParams
	}{
		{"binary", SendParams{Kind: KindBinary, Text: "x"}},
		{"empty", SendParams{Kind: KindText, Text: "   "}},
		{"too large", SendParams{Kind: KindText, Text: strings.Repeat("a", maxMessageBytes+1)}},
	}
	for _, item := range cases {
		item.send.StreamID = opened.StreamID
		_, failure := manager.Send(item.send)
		if failure == nil {
			t.Fatalf("%s: expected an error", item.name)
		}
		if failure.Code != apperr.CodeInvalidParams {
			t.Fatalf("%s: expected invalid-params, got %d", item.name, failure.Code)
		}
	}
}

func TestWaitValidatesParams(t *testing.T) {
	manager := NewManager()
	defer manager.CloseAll()

	if _, failure := manager.Wait(WaitParams{}); failure == nil || failure.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected missing streamId to be invalid")
	}
	if _, failure := manager.Wait(WaitParams{StreamID: "ws_x", WaitMs: 100}); failure == nil || failure.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected short waitMs to be invalid")
	}
	if _, failure := manager.Wait(WaitParams{StreamID: "ws_x", WaitMs: 5000}); failure == nil {
		t.Fatal("expected unknown session to be invalid")
	}
	if failure := manager.Close(CloseParams{}); failure == nil || failure.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected missing streamId to be invalid")
	}
}

func TestValidCloseCode(t *testing.T) {
	for _, code := range []int{1000, 1001, 1003, 1007, 1013, 3000, 4999} {
		if !validCloseCode(code) {
			t.Fatalf("%d should be accepted", code)
		}
	}
	for _, code := range []int{0, 999, 1004, 1005, 1006, 1015, 2999, 5000} {
		if validCloseCode(code) {
			t.Fatalf("%d should be rejected", code)
		}
	}
}

func TestTruncateCloseReasonKeepsUTF8(t *testing.T) {
	reason := strings.Repeat("中", 100)
	trimmed := truncateCloseReason(reason)
	if len(trimmed) > 123 {
		t.Fatalf("reason too long: %d bytes", len(trimmed))
	}
	if !json.Valid([]byte(`"` + trimmed + `"`)) {
		t.Fatalf("reason is not valid UTF-8: %q", trimmed)
	}
}

// acceptKey 计算 Sec-WebSocket-Accept，供手写 101 响应的用例使用。
func acceptKey(challenge string) string {
	digest := sha1.Sum([]byte(challenge + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(digest[:])
}
