package rpc

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/wstool"
)

// 走 Dispatch 的完整链路：ws/open → ws/send → ws/wait → ws/close。
// 它同时验证参数解码（JSON 字段名）与会话表接线，而不只是 wstool 内部行为。
func TestWebSocketSessionThroughDispatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			messageType, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(messageType, data); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	opened, failure := handler.Dispatch(MethodWSOpen, mustJSON(t, map[string]any{
		"url":       "ws" + strings.TrimPrefix(server.URL, "http"),
		"timeoutMs": 5000,
		"requestId": "ws-1",
	}))
	if failure != nil {
		t.Fatalf("open failed: %v", failure)
	}
	streamID := opened.(*wstool.OpenResult).StreamID
	if streamID == "" {
		t.Fatal("open did not return a streamId")
	}

	sent, failure := handler.Dispatch(MethodWSSend, mustJSON(t, map[string]any{
		"streamId": streamID,
		"kind":     "text",
		"text":     "ping",
	}))
	if failure != nil {
		t.Fatalf("send failed: %v", failure)
	}
	if sent.(*wstool.SendResult).OutSeq != 1 {
		t.Fatalf("unexpected send result %+v", sent)
	}

	// 请求 context 已经转交给会话：取消 requestId 不该影响已建立的连接。
	if _, failure := handler.Dispatch(MethodRequestCancel, mustJSON(t, map[string]any{"requestId": "ws-1"})); failure != nil {
		t.Fatalf("cancel failed: %v", failure)
	}

	waited, failure := handler.Dispatch(MethodWSWait, mustJSON(t, map[string]any{
		"streamId": streamID,
		"waitMs":   5000,
	}))
	if failure != nil {
		t.Fatalf("wait failed: %v", failure)
	}
	result := waited.(*wstool.WaitResult)
	if len(result.Messages) != 1 || result.Messages[0].Text != "ping" {
		t.Fatalf("unexpected wait result %+v", result)
	}

	if _, failure := handler.Dispatch(MethodWSClose, mustJSON(t, map[string]any{"streamId": streamID})); failure != nil {
		t.Fatalf("close failed: %v", failure)
	}

	ended, failure := handler.Dispatch(MethodWSWait, mustJSON(t, map[string]any{
		"streamId": streamID,
		"waitMs":   5000,
	}))
	if failure != nil {
		t.Fatalf("final wait failed: %v", failure)
	}
	if !ended.(*wstool.WaitResult).Ended {
		t.Fatalf("expected the session to be ended, got %+v", ended)
	}
}

// 握手失败要通过 JSON-RPC 把 details 一起带回去：前端靠 status/headers/bodyPreview
// 展示"服务端为什么拒绝"，只有 message 是看不出原因的。
func TestWebSocketHandshakeErrorCarriesDetails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"missing token"}`))
	}))
	defer server.Close()

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	_, failure := handler.Dispatch(MethodWSOpen, mustJSON(t, map[string]any{
		"url": "ws" + strings.TrimPrefix(server.URL, "http"),
	}))
	if failure == nil {
		t.Fatal("expected the handshake to fail")
	}
	if failure.Kind != apperr.KindAuth {
		t.Fatalf("expected auth kind, got %q", failure.Kind)
	}
	encoded, err := json.Marshal(failure)
	if err != nil {
		t.Fatalf("cannot encode error: %v", err)
	}
	var payload struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("cannot decode error: %v", err)
	}
	if payload.Data["status"] != float64(http.StatusUnauthorized) {
		t.Fatalf("expected status in data, got %v", payload.Data["status"])
	}
	if payload.Data["bodyPreview"] == "" {
		t.Fatalf("expected body preview in data, got %v", payload.Data)
	}
}

// 参数错误必须在边界就被拒绝：不传 url 时不应该去建连接。
func TestWebSocketOpenRequiresURL(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	_, failure := handler.Dispatch(MethodWSOpen, mustJSON(t, map[string]any{"url": "   "}))
	if failure == nil || failure.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected invalid-params, got %+v", failure)
	}
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("cannot marshal params: %v", err)
	}
	return encoded
}
