package rpc

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/httptool"
	"github.com/jlian/dbx-plugin-api-tester/internal/ssetool"
)

func TestPingReportsIdentityAndMethods(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")

	result, err := handler.Dispatch(MethodPing, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ping, ok := result.(*PingResult)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	if !ping.OK || ping.ID != "com.jlian.apitester" || ping.Version != "0.0.1" {
		t.Fatalf("unexpected ping payload: %+v", ping)
	}
	if len(ping.Methods) != 24 {
		t.Fatalf("expected 24 methods, got %v", ping.Methods)
	}
}

// 未知方法必须返回 method-not-found，而不是内部错误：
// 前端与宿主靠这个码区分"调用写错了"和"插件崩了"。
func TestUnknownMethodReturnsMethodNotFound(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")

	_, err := handler.Dispatch("not/a/method", nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if err.Code != apperr.CodeMethodNotFound {
		t.Fatalf("expected method-not-found code, got %d", err.Code)
	}
}

// 参数解不出来时必须是 invalid-params，且不能把坏数据交给业务层。
func TestMalformedParamsReturnsInvalidParams(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")

	for _, method := range []string{
		MethodHTTPSend,
		MethodGRPCServices,
		MethodGRPCMethods,
		MethodGRPCInvoke,
		MethodRequestCancel,
		MethodHTTPDownloadStart,
		MethodHTTPDownloadRead,
		MethodHTTPDownloadCancel,
		MethodCollectionParse,
		MethodCollectionBuild,
		MethodGRPCStreamOpen,
		MethodGRPCStreamSend,
		MethodGRPCStreamWait,
		MethodGRPCStreamHalfClose,
		MethodGRPCStreamClose,
		MethodWSOpen,
		MethodWSSend,
		MethodWSWait,
		MethodWSClose,
	} {
		_, err := handler.Dispatch(method, json.RawMessage(`{"timeoutMs":"not-a-number"}`))
		if err == nil {
			t.Fatalf("%s: expected an error", method)
		}
		if err.Code != apperr.CodeInvalidParams {
			t.Fatalf("%s: expected invalid-params code, got %d", method, err.Code)
		}
	}
}

// 空 params 与 null 都应当被接受（调用方可以不传），由业务层决定缺什么算错。
func TestEmptyParamsIsAccepted(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")

	for _, raw := range []json.RawMessage{nil, json.RawMessage(``), json.RawMessage(`null`)} {
		_, err := handler.Dispatch(MethodHTTPSend, raw)
		if err == nil {
			t.Fatal("expected the handler to report a missing URL")
		}
		if err.Code != apperr.CodeInvalidParams {
			t.Fatalf("expected invalid-params for missing URL, got %d (%s)", err.Code, err.Message)
		}
	}
}

// Methods() 声明的每个方法都必须真的能路由到实现。
// 这条测试防止"登记了但没实现"的漂移。
func TestDeclaredMethodsAreImplemented(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	for _, method := range Methods() {
		_, err := handler.Dispatch(method, json.RawMessage(`{}`))
		if err != nil && err.Code == apperr.CodeMethodNotFound {
			t.Fatalf("%s is declared but not implemented", method)
		}
	}
}

// 完整的分块暂存链路：begin → chunk → http/send 引用 uploadId → 发送后仍可重发。
func TestStagedUploadFlow(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	begin, beginError := handler.Dispatch(MethodUploadBegin, json.RawMessage(`{"fileName":"note.txt","size":5}`))
	if beginError != nil {
		t.Fatalf("begin failed: %v", beginError)
	}
	uploadID := begin.(*UploadBeginResult).UploadID
	if uploadID == "" {
		t.Fatal("expected an upload id")
	}

	chunk, chunkError := handler.Dispatch(MethodUploadChunk, json.RawMessage(
		`{"uploadId":"`+uploadID+`","dataBase64":"aGVsbG8="}`,
	))
	if chunkError != nil {
		t.Fatalf("chunk failed: %v", chunkError)
	}
	if chunk.(*UploadChunkResult).Size != 5 {
		t.Fatalf("unexpected size: %+v", chunk)
	}

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		reader, err := request.MultipartReader()
		if err != nil {
			t.Errorf("cannot read multipart body: %v", err)
			return
		}
		part, partError := reader.NextPart()
		if partError != nil {
			t.Errorf("cannot read multipart part: %v", partError)
			return
		}
		data, _ := io.ReadAll(part)
		_, _ = writer.Write([]byte(part.FormName() + ":" + part.FileName() + "=" + string(data)))
	}))
	defer server.Close()

	params, marshalError := json.Marshal(map[string]any{
		"method":       "POST",
		"url":          server.URL,
		"bodyEncoding": "multipart",
		"multipart": map[string]any{
			"files": []map[string]any{{
				"name":     "upload",
				"fileName": "note.txt",
				"uploadId": uploadID,
			}},
		},
	})
	if marshalError != nil {
		t.Fatalf("cannot encode params: %v", marshalError)
	}
	result, sendError := handler.Dispatch(MethodHTTPSend, params)
	if sendError != nil {
		t.Fatalf("send failed: %v", sendError)
	}
	if result.(*HTTPSendResult).BodyText != "upload:note.txt=hello" {
		t.Fatalf("unexpected echo: %q", result.(*HTTPSendResult).BodyText)
	}
	// 发送只读取暂存文件；同一个 uploadId 必须能继续复用（用户改完 URL/header 再发）。
	if _, statError := handler.uploads.Stat(uploadID); statError != nil {
		t.Fatalf("expected the staged upload to stay available after sending: %v", statError)
	}
	again, againError := handler.Dispatch(MethodHTTPSend, params)
	if againError != nil {
		t.Fatalf("second send failed: %v", againError)
	}
	if again.(*HTTPSendResult).BodyText != "upload:note.txt=hello" {
		t.Fatalf("unexpected second echo: %q", again.(*HTTPSendResult).BodyText)
	}
}

// 中止暂存文件应当幂等：重复 abort 返回 false，而不是报错。
func TestUploadAbortIsIdempotent(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	begin, beginError := handler.Dispatch(MethodUploadBegin, json.RawMessage(`{"fileName":"note.txt","size":0}`))
	if beginError != nil {
		t.Fatalf("begin failed: %v", beginError)
	}
	uploadID := begin.(*UploadBeginResult).UploadID
	for index, expected := range []bool{true, false} {
		raw, _ := json.Marshal(map[string]string{"uploadId": uploadID})
		result, err := handler.Dispatch(MethodUploadAbort, raw)
		if err != nil {
			t.Fatalf("abort %d failed: %v", index, err)
		}
		if result.(*UploadAbortResult).Aborted != expected {
			t.Fatalf("abort %d: unexpected result %+v", index, result)
		}
	}
}

func TestCancelUnknownRequestIsNotAnError(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")

	result, err := handler.Dispatch(MethodRequestCancel, json.RawMessage(`{"requestId":"missing"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	canceled, ok := result.(*CancelResult)
	if !ok || canceled.Canceled {
		t.Fatalf("expected canceled=false for an unknown request, got %#v", result)
	}
}

func TestCancelRequiresRequestID(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")

	_, err := handler.Dispatch(MethodRequestCancel, json.RawMessage(`{"requestId":"  "}`))
	if err == nil || err.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected invalid-params, got %#v", err)
	}
}

// 请求正在阻塞时，第二条 RPC（request/cancel）必须能立刻打断它：
// 这正是"发送后可以点终止"的完整链路，不能只在 httptool 层验证。
func TestCancelStopsInFlightRequest(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		<-release
		_, _ = writer.Write([]byte("late"))
	}))
	defer server.Close()
	defer close(release)

	handler := New("com.jlian.apitester", "0.0.1")
	params, marshalError := json.Marshal(map[string]any{
		"method":    "GET",
		"url":       server.URL,
		"timeoutMs": 5000,
		"requestId": "req-1",
	})
	if marshalError != nil {
		t.Fatalf("cannot marshal params: %v", marshalError)
	}

	type outcome struct {
		result any
		err    *apperr.Error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := handler.Dispatch(MethodHTTPSend, params)
		done <- outcome{result: result, err: err}
	}()

	// 取消可能比 send 的登记更早到达（会被登记表记为预取消），所以这里
	// 一直重试到真正命中，或者 send 已经返回。
	deadline := time.Now().Add(2 * time.Second)
	for {
		result, err := handler.Dispatch(MethodRequestCancel, json.RawMessage(`{"requestId":"req-1"}`))
		if err != nil {
			t.Fatalf("unexpected cancel error: %v", err)
		}
		if result.(*CancelResult).Canceled {
			break
		}
		select {
		case out := <-done:
			assertCanceledOutcome(t, out.result, out.err)
			return
		case <-time.After(5 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the request was never registered for cancellation")
		}
	}

	select {
	case out := <-done:
		assertCanceledOutcome(t, out.result, out.err)
	case <-time.After(3 * time.Second):
		t.Fatal("http/send did not return after request/cancel")
	}
}

func assertCanceledOutcome(t *testing.T, result any, err *apperr.Error) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a canceled error, got result %#v", result)
	}
	if err.Kind != apperr.KindCanceled {
		t.Fatalf("expected canceled kind, got %q (%s)", err.Kind, err.Message)
	}
}

// 会话方法在没有 streamId 时必须给出参数错误；close 是例外——幂等，未知 id 也成功。
func TestStreamMethodsRequireStreamID(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	for _, method := range []string{MethodGRPCStreamSend, MethodGRPCStreamWait, MethodGRPCStreamHalfClose} {
		_, err := handler.Dispatch(method, json.RawMessage(`{}`))
		if err == nil || err.Code != apperr.CodeInvalidParams {
			t.Fatalf("%s: expected invalid-params for a missing streamId, got %#v", method, err)
		}
	}

	result, err := handler.Dispatch(MethodGRPCStreamClose, json.RawMessage(`{"streamId":"missing"}`))
	if err != nil {
		t.Fatalf("close of an unknown stream must be idempotent: %v", err)
	}
	if result == nil {
		t.Fatal("close should return an empty result")
	}
}

// open 缺服务/方法时要在建连接之前拒绝。
func TestStreamOpenRequiresMethod(t *testing.T) {
	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	_, err := handler.Dispatch(MethodGRPCStreamOpen, json.RawMessage(`{}`))
	if err == nil || err.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected invalid-params for a missing method, got %#v", err)
	}
}

// 下载的三条 RPC 必须能真正串起来：start 拿会话 → read 逐块取 → 会话在 EOF 后关闭。
func TestDownloadMethodsStreamBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/octet-stream")
		writer.Header().Set("Content-Disposition", `attachment; filename="payload.bin"`)
		_, _ = writer.Write([]byte("0123456789"))
	}))
	defer server.Close()

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	raw, marshalError := json.Marshal(map[string]any{
		"method":     "GET",
		"url":        server.URL,
		"downloadId": "dl-1",
	})
	if marshalError != nil {
		t.Fatalf("cannot marshal params: %v", marshalError)
	}

	result, err := handler.Dispatch(MethodHTTPDownloadStart, raw)
	if err != nil {
		t.Fatalf("start failed: %v", err)
	}
	start, ok := result.(*httptool.DownloadStartResult)
	if !ok {
		t.Fatalf("unexpected start result type %T", result)
	}
	if start.DownloadID != "dl-1" || start.FileName != "payload.bin" || start.ContentLength != 10 {
		t.Fatalf("unexpected start result: %+v", start)
	}

	readRaw, _ := json.Marshal(map[string]any{"downloadId": "dl-1", "maxBytes": 4})
	var body []byte
	for {
		result, err := handler.Dispatch(MethodHTTPDownloadRead, readRaw)
		if err != nil {
			t.Fatalf("read failed: %v", err)
		}
		chunk, ok := result.(*httptool.DownloadReadResult)
		if !ok {
			t.Fatalf("unexpected read result type %T", result)
		}
		body = append(body, []byte(chunk.DataBase64)...) // 内容本身是 base64，长度断言只看 eof/结束
		if chunk.Eof {
			break
		}
	}
	if len(body) == 0 {
		t.Fatal("expected at least one chunk")
	}

	// EOF 之后会话已关闭，再读必须是参数错误；取消是幂等的。
	if _, err := handler.Dispatch(MethodHTTPDownloadRead, readRaw); err == nil || err.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected invalid-params after EOF, got %#v", err)
	}
	cancelResult, err := handler.Dispatch(MethodHTTPDownloadCancel, json.RawMessage(`{"downloadId":"dl-1"}`))
	if err != nil {
		t.Fatalf("cancel failed: %v", err)
	}
	if cancelResult.(*CancelResult).Canceled {
		t.Fatal("cancel after EOF should report false")
	}
	if _, err := handler.Dispatch(MethodHTTPDownloadCancel, json.RawMessage(`{"downloadId":"  "}`)); err == nil || err.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected invalid-params for a blank downloadId, got %#v", err)
	}
}

// http/send 必须原样透传 TRACE / CONNECT：后端只做 token 校验、没有方法白名单，
// RPC 层不能吞掉或改写这两个动词——界面下拉里已经能选，发不出去才是 bug。
func TestHTTPSendPassesTraceAndConnectThrough(t *testing.T) {
	seen := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		seen <- request.Method + " " + request.RequestURI
		writer.Header().Set("Content-Type", "text/plain")
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	for _, method := range []string{"TRACE", "CONNECT"} {
		params, marshalError := json.Marshal(map[string]any{"method": method, "url": server.URL + "/m"})
		if marshalError != nil {
			t.Fatalf("marshal params: %v", marshalError)
		}
		result, failure := handler.Dispatch(MethodHTTPSend, params)
		if failure != nil {
			t.Fatalf("%s: unexpected error: %v", method, failure)
		}
		send, ok := result.(*HTTPSendResult)
		if !ok {
			t.Fatalf("%s: unexpected result type %T", method, result)
		}
		if send.Status != http.StatusOK {
			t.Fatalf("%s: status = %d", method, send.Status)
		}
		if send.Request == nil || send.Request.Method != method {
			t.Fatalf("%s: sent request = %+v", method, send.Request)
		}
		if got, want := <-seen, method+" /m"; got != want {
			t.Fatalf("server saw %q, want %q", got, want)
		}
	}
}

// 事件流由 http/send 自动识别：响应头是 text/event-stream 时返回 stream，
// 后续用 sse/stream/wait 增量取事件。
func TestHTTPSendDetectsEventStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: greeting\nid: 9\ndata: hi\n\n")
		w.(http.Flusher).Flush()
	}))
	defer server.Close()

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	params, err := json.Marshal(map[string]any{"url": server.URL, "timeoutMs": 5000})
	if err != nil {
		t.Fatalf("cannot marshal params: %v", err)
	}
	opened, pluginError := handler.Dispatch(MethodHTTPSend, params)
	if pluginError != nil {
		t.Fatalf("http send failed: %s", pluginError.Message)
	}
	sent, ok := opened.(*HTTPSendResult)
	if !ok || sent.Stream == nil || sent.Stream.StreamID == "" {
		t.Fatalf("expected a stream result, got %#v", opened)
	}
	if sent.Status != http.StatusOK || sent.BodyKind != "stream" {
		t.Fatalf("unexpected meta %#v", sent.SendResult)
	}
	if sent.Stream.Kind != "sse" {
		t.Fatalf("unexpected stream kind %q", sent.Stream.Kind)
	}

	var ended *ssetool.WaitResult
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		rawWait, _ := json.Marshal(map[string]any{"streamId": sent.Stream.StreamID, "waitMs": 5000})
		waited, pluginError := handler.Dispatch(MethodSSEStreamWait, rawWait)
		if pluginError != nil {
			t.Fatalf("sse wait failed: %s", pluginError.Message)
		}
		batch := waited.(*ssetool.WaitResult)
		if batch.Ended {
			ended = batch
			break
		}
	}
	if ended == nil || ended.Reason != ssetool.ReasonEOF {
		t.Fatalf("unexpected end %#v", ended)
	}

	rawClose, _ := json.Marshal(map[string]any{"streamId": sent.Stream.StreamID})
	if _, pluginError := handler.Dispatch(MethodSSEStreamClose, rawClose); pluginError != nil {
		t.Fatalf("sse close failed: %s", pluginError.Message)
	}
}

// 非事件流仍然是原来的 http/send：一次读完，返回正文。
func TestHTTPSendBuffersPlainResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"token expired"}`)
	}))
	defer server.Close()

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	params, _ := json.Marshal(map[string]any{"url": server.URL, "timeoutMs": 5000})
	result, pluginError := handler.Dispatch(MethodHTTPSend, params)
	if pluginError != nil {
		t.Fatalf("http send failed: %s", pluginError.Message)
	}
	sent, ok := result.(*HTTPSendResult)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	if sent.Stream != nil {
		t.Fatalf("plain response must not create a stream: %#v", sent.Stream)
	}
	if sent.Status != http.StatusUnauthorized || !strings.Contains(sent.BodyText, "token expired") {
		t.Fatalf("unexpected response %#v", sent.SendResult)
	}

	// 前端直接读 data.status / data.bodyText：HTTPSendResult 必须把 SendResult
	// 的字段展平，而不是多包一层。
	encoded, marshalError := json.Marshal(sent)
	if marshalError != nil {
		t.Fatalf("cannot marshal result: %v", marshalError)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("cannot unmarshal result: %v", err)
	}
	if payload["status"] != float64(http.StatusUnauthorized) {
		t.Fatalf("status is not flattened: %s", encoded)
	}
	if _, exists := payload["stream"]; exists {
		t.Fatalf("plain response must not carry a stream field: %s", encoded)
	}
}

// 普通响应的"整请求超时"不能因为改走流式打开而失效：响应头到了之后，
// 正文读得慢，仍然要按 timeoutMs 报 timeout。
func TestHTTPSendTimesOutWhileReadingBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, "late body")
	}))
	defer server.Close()

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	params, _ := json.Marshal(map[string]any{"url": server.URL, "timeoutMs": 100})
	_, failure := handler.Dispatch(MethodHTTPSend, params)
	if failure == nil {
		t.Fatal("expected a timeout while reading the body")
	}
	if failure.Kind != apperr.KindTimeout {
		t.Fatalf("expected timeout kind, got %q (%s)", failure.Kind, failure.Message)
	}
}

// 事件流的寿命不受 timeoutMs 约束：握手超时之后，服务端还可以继续推事件。
func TestHTTPSendStreamSurvivesHandshakeTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(250 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "data: second\n\n")
	}))
	defer server.Close()

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	params, _ := json.Marshal(map[string]any{"url": server.URL, "timeoutMs": 100})
	opened, pluginError := handler.Dispatch(MethodHTTPSend, params)
	if pluginError != nil {
		t.Fatalf("http send failed: %s", pluginError.Message)
	}
	sent := opened.(*HTTPSendResult)
	if sent.Stream == nil {
		t.Fatalf("expected a stream, got %#v", sent.SendResult)
	}

	events := 0
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		rawWait, _ := json.Marshal(map[string]any{"streamId": sent.Stream.StreamID, "waitMs": 5000})
		waited, pluginError := handler.Dispatch(MethodSSEStreamWait, rawWait)
		if pluginError != nil {
			t.Fatalf("sse wait failed: %s", pluginError.Message)
		}
		batch := waited.(*ssetool.WaitResult)
		events += len(batch.Events)
		if batch.Ended {
			break
		}
	}
	if events != 2 {
		t.Fatalf("expected both events after the handshake timeout, got %d", events)
	}
}

// request/cancel 对已建立的事件流会话必须按"用户主动终止"收尾（P3-2）。
//
// 会话接管请求生命周期后，inflight 里已经没有这条请求：只 cancel context 会让
// 读循环以 read_error 收尾，用户看到的是"读取失败"而不是"已取消"。
func TestCancelClosesAdoptedEventStream(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		// 保持连接不结束，等用例主动取消。
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)

	handler := New("com.jlian.apitester", "0.0.1")
	defer handler.Close()

	params, _ := json.Marshal(map[string]any{
		"url":       server.URL,
		"timeoutMs": 5000,
		"requestId": "req-sse-1",
	})
	opened, pluginError := handler.Dispatch(MethodHTTPSend, params)
	if pluginError != nil {
		t.Fatalf("http send failed: %s", pluginError.Message)
	}
	sent := opened.(*HTTPSendResult)
	if sent.Stream == nil || sent.Stream.StreamID == "" {
		t.Fatalf("expected a stream result, got %#v", opened)
	}

	// 先取走首条事件，确认会话确实在跑。
	rawWait, _ := json.Marshal(map[string]any{"streamId": sent.Stream.StreamID, "waitMs": 5000})
	waited, pluginError := handler.Dispatch(MethodSSEStreamWait, rawWait)
	if pluginError != nil {
		t.Fatalf("sse wait failed: %s", pluginError.Message)
	}
	if batch := waited.(*ssetool.WaitResult); len(batch.Events) == 0 {
		t.Fatalf("expected the first event, got %#v", batch)
	}

	rawCancel, _ := json.Marshal(map[string]any{"requestId": "req-sse-1"})
	canceled, pluginError := handler.Dispatch(MethodRequestCancel, rawCancel)
	if pluginError != nil {
		t.Fatalf("cancel failed: %s", pluginError.Message)
	}
	if !canceled.(*CancelResult).Canceled {
		t.Fatal("cancel must report that it closed the session")
	}

	// 收尾原因必须是 closed，而不是 read_error。
	var ended *ssetool.WaitResult
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		rawWait, _ := json.Marshal(map[string]any{"streamId": sent.Stream.StreamID, "waitMs": 5000})
		waited, pluginError := handler.Dispatch(MethodSSEStreamWait, rawWait)
		if pluginError != nil {
			// 会话已被 CloseByRequest 从表里摘掉，wait 找不到属正常收尾。
			break
		}
		batch := waited.(*ssetool.WaitResult)
		if batch.Ended {
			ended = batch
			break
		}
	}
	if ended != nil && ended.Reason != ssetool.ReasonClosed {
		t.Fatalf("expected reason %q, got %q (%s)", ssetool.ReasonClosed, ended.Reason, ended.Message)
	}
}
