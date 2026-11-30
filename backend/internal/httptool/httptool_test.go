package httptool

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/uploads"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

func TestSendHTTPGet(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Test", "yes")
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte(`{"ok":true,"method":"` + request.Method + `"}`))
	}))
	defer server.Close()

	result, pluginError := Send(context.Background(), SendParams{Method: "GET", URL: server.URL})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	if result.Status != 200 || result.StatusText != "OK" {
		t.Fatalf("unexpected status: %d %q", result.Status, result.StatusText)
	}
	if result.BodyKind != "text" || !strings.Contains(result.BodyText, `"ok":true`) {
		t.Fatalf("unexpected body: %q", result.BodyText)
	}
	if result.ContentType != "application/json" {
		t.Fatalf("unexpected content type: %q", result.ContentType)
	}
	if !hasHeader(result.Headers, "X-Test", "yes") {
		t.Fatalf("missing response header: %v", result.Headers)
	}
}

func TestSendHTTPPostBodyAndHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		writer.Header().Set("Content-Type", "text/plain")
		_, _ = writer.Write([]byte(request.Method + "|" + request.Header.Get("X-Custom") + "|" + string(body)))
	}))
	defer server.Close()

	result, pluginError := Send(context.Background(), SendParams{
		Method:       "post",
		URL:          server.URL,
		Headers:      []values.KeyValue{{Name: "X-Custom", Value: "abc"}},
		BodyText:     `{"hello":"world"}`,
		BodyEncoding: "text",
	})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	if result.BodyText != `POST|abc|{"hello":"world"}` {
		t.Fatalf("unexpected echo: %q", result.BodyText)
	}
}

func TestSendHTTPBase64Body(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		_, _ = writer.Write([]byte(base64.StdEncoding.EncodeToString(body)))
	}))
	defer server.Close()

	payload := []byte{0, 1, 2, 3, 254, 255}
	result, pluginError := Send(context.Background(), SendParams{
		Method:       "PUT",
		URL:          server.URL,
		BodyBase64:   base64.StdEncoding.EncodeToString(payload),
		BodyEncoding: "base64",
	})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	if result.BodyText != base64.StdEncoding.EncodeToString(payload) {
		t.Fatalf("unexpected body: %q", result.BodyText)
	}
}

func TestSendHTTPBinaryResponse(t *testing.T) {
	payload := []byte{0, 1, 2, 3, 200, 255}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/octet-stream")
		_, _ = writer.Write(payload)
	}))
	defer server.Close()

	result, pluginError := Send(context.Background(), SendParams{Method: "GET", URL: server.URL})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	if result.BodyKind != "binary" {
		t.Fatalf("unexpected body kind: %q", result.BodyKind)
	}
	decoded, err := base64.StdEncoding.DecodeString(result.BodyBase64)
	if err != nil || string(decoded) != string(payload) {
		t.Fatalf("unexpected binary payload: %v", err)
	}
}

func TestSendHTTPRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/redirect" {
			http.Redirect(writer, request, "/final", http.StatusFound)
			return
		}
		_, _ = writer.Write([]byte("final"))
	}))
	defer server.Close()

	follow := true
	result, pluginError := Send(context.Background(), SendParams{Method: "GET", URL: server.URL + "/redirect", FollowRedirects: &follow})
	if pluginError != nil {
		t.Fatalf("unexpected error when following redirects: %v", pluginError)
	}
	if result.Status != 200 || result.BodyText != "final" {
		t.Fatalf("unexpected followed redirect result: %d %q", result.Status, result.BodyText)
	}
	if len(result.Redirects) != 1 || result.Redirects[0].Status != http.StatusFound {
		t.Fatalf("unexpected redirect chain: %+v", result.Redirects)
	}

	noFollow := false
	result, pluginError = Send(context.Background(), SendParams{Method: "GET", URL: server.URL + "/redirect", FollowRedirects: &noFollow})
	if pluginError != nil {
		t.Fatalf("unexpected error without redirects: %v", pluginError)
	}
	if result.Status != http.StatusFound {
		t.Fatalf("expected the 302 response, got %d", result.Status)
	}
}

func TestSendHTTPTruncatesLargeBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/plain")
		_, _ = writer.Write([]byte(strings.Repeat("a", 4096)))
	}))
	defer server.Close()

	result, pluginError := Send(context.Background(), SendParams{Method: "GET", URL: server.URL, MaxBodyBytes: 1024})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	if !result.Truncated || result.SizeBytes != 1024 || len(result.BodyText) != 1024 {
		t.Fatalf("unexpected truncation: truncated=%v size=%d length=%d", result.Truncated, result.SizeBytes, len(result.BodyText))
	}
}

func TestSendHTTPTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = writer.Write([]byte("late"))
	}))
	defer server.Close()

	_, pluginError := Send(context.Background(), SendParams{Method: "GET", URL: server.URL, TimeoutMs: 50})
	if pluginError == nil {
		t.Fatal("expected a timeout error")
	}
	if pluginError.Kind != apperr.KindTimeout {
		t.Fatalf("expected timeout kind, got %q", pluginError.Kind)
	}
	if pluginError.Code != apperr.CodeUpstream {
		t.Fatalf("expected upstream code, got %d", pluginError.Code)
	}
}

// 用户点终止时，错误分类必须是 canceled 而不是 timeout：
// 前端据此显示"已终止"，也不该提示去检查网络或加大超时。
func TestSendHTTPCanceledByUser(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		<-release
		_, _ = writer.Write([]byte("late"))
	}))
	defer server.Close()
	defer close(release)

	ctx, cancel := context.WithCancelCause(context.Background())
	time.AfterFunc(50*time.Millisecond, func() { cancel(apperr.ErrCanceled) })

	_, pluginError := Send(ctx, SendParams{Method: "GET", URL: server.URL, TimeoutMs: 5000})
	if pluginError == nil {
		t.Fatal("expected the request to be canceled")
	}
	if pluginError.Kind != apperr.KindCanceled {
		t.Fatalf("expected canceled kind, got %q (%s)", pluginError.Kind, pluginError.Message)
	}
	if pluginError.Code != apperr.CodeUpstream {
		t.Fatalf("expected upstream code, got %d", pluginError.Code)
	}
}

func TestSendHTTPValidation(t *testing.T) {
	cases := []SendParams{
		{Method: "GET", URL: ""},
		{Method: "GET", URL: "ftp://example.com/file"},
		{Method: "GET", URL: "example.com"},
		{Method: "IN VALID", URL: "http://example.com"},
		{Method: "GET", URL: "http://example.com", Headers: []values.KeyValue{{Name: "X-Test", Value: "bad\r\nInjected: 1"}}},
		{Method: "GET", URL: "http://example.com", Headers: []values.KeyValue{{Name: "Bad Name", Value: "x"}}},
	}
	for index, params := range cases {
		if _, pluginError := Send(context.Background(), params); pluginError == nil {
			t.Fatalf("case %d should be rejected", index)
		}
	}
}

func hasHeader(entries []values.KeyValue, name, value string) bool {
	for _, entry := range entries {
		if strings.EqualFold(entry.Name, name) && entry.Value == value {
			return true
		}
	}
	return false
}

// 空正文不能退化成 chunked：客户端用自定义 reader 时如果不换 NoBody，
// POST 会带上 Transfer-Encoding: chunked，部分网关会直接拒绝。
func TestSendHTTPEmptyBodyIsNotChunked(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if len(request.TransferEncoding) != 0 {
			t.Errorf("unexpected transfer encoding: %v", request.TransferEncoding)
		}
		if request.ContentLength != 0 {
			t.Errorf("unexpected content length: %d", request.ContentLength)
		}
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	if _, pluginError := Send(context.Background(), SendParams{
		Method:       "POST",
		URL:          server.URL,
		BodyEncoding: "none",
	}); pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
}

func TestSendHTTPMultipartBody(t *testing.T) {
	fileContent := "hello multipart file"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !strings.HasPrefix(request.Header.Get("Content-Type"), "multipart/form-data; boundary=") {
			t.Errorf("unexpected content type: %q", request.Header.Get("Content-Type"))
		}
		reader, err := request.MultipartReader()
		if err != nil {
			t.Errorf("cannot read multipart body: %v", err)
			return
		}
		fields := map[string]string{}
		files := map[string]string{}
		for {
			part, partError := reader.NextPart()
			if partError == io.EOF {
				break
			}
			if partError != nil {
				t.Errorf("cannot read multipart part: %v", partError)
				return
			}
			data, _ := io.ReadAll(part)
			if part.FileName() != "" {
				files[part.FormName()] = part.FileName() + "|" + string(data)
				continue
			}
			fields[part.FormName()] = string(data)
		}
		_, _ = writer.Write([]byte(fields["title"] + "|" + files["upload"]))
	}))
	defer server.Close()

	result, pluginError := Send(context.Background(), SendParams{
		Method:       "POST",
		URL:          server.URL,
		BodyEncoding: "multipart",
		// 用户手填的 Content-Type 一定和 sidecar 生成的 boundary 对不上，必须被覆盖。
		Headers: []values.KeyValue{{Name: "Content-Type", Value: "text/plain"}},
		Multipart: &MultipartBody{
			Fields: []values.KeyValue{{Name: "title", Value: "hello"}},
			Files: []MultipartFile{{
				Name:        "upload",
				FileName:    "note.txt",
				ContentType: "text/plain",
				Base64:      base64.StdEncoding.EncodeToString([]byte(fileContent)),
			}},
		},
	})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	if result.BodyText != "hello|note.txt|"+fileContent {
		t.Fatalf("unexpected echo: %q", result.BodyText)
	}
}

// 请求头回显：用户填的、插件补的都要能看到，Host/Content-Length 不在
// request.Header 里，必须单独补成条目，否则界面上会漏掉线上真实存在的头。
func TestSendHTTPEchoesSentRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	result, pluginError := Send(context.Background(), SendParams{
		Method:       "POST",
		URL:          server.URL + "/path?q=1",
		Headers:      []values.KeyValue{{Name: "X-Custom", Value: "abc"}},
		BodyText:     `{"hello":"world"}`,
		BodyEncoding: "text",
	})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	sent := result.Request
	if sent == nil {
		t.Fatal("sent request is missing")
	}
	if sent.Method != "POST" || sent.URL != server.URL+"/path?q=1" {
		t.Fatalf("unexpected request line: %s %s", sent.Method, sent.URL)
	}
	if sent.HTTPVersion != "HTTP/1.1" {
		t.Fatalf("unexpected http version: %q", sent.HTTPVersion)
	}
	if !hasHeader(sent.Headers, "Host", strings.TrimPrefix(server.URL, "http://")) {
		t.Fatalf("missing host header: %v", sent.Headers)
	}
	if !hasHeader(sent.Headers, "X-Custom", "abc") {
		t.Fatalf("missing custom header: %v", sent.Headers)
	}
	if !hasHeader(sent.Headers, "User-Agent", "DBX-API-Tester/"+Version()) {
		t.Fatalf("missing auto user-agent: %v", sent.Headers)
	}
	if !hasHeader(sent.Headers, "Content-Length", "17") || sent.ContentLength != 17 {
		t.Fatalf("unexpected content length: %d %v", sent.ContentLength, sent.Headers)
	}
	// 展示顺序按报文习惯：Host 在第一行。
	if len(sent.Headers) == 0 || sent.Headers[0].Name != "Host" {
		t.Fatalf("host must be the first entry: %v", sent.Headers)
	}
	if sent.Body == nil || sent.Body.Kind != "text" || sent.Body.Size != 17 {
		t.Fatalf("unexpected body summary: %+v", sent.Body)
	}
	if sent.Body.Text != `{"hello":"world"}` || sent.Body.Truncated {
		t.Fatalf("unexpected body echo: %q truncated=%v", sent.Body.Text, sent.Body.Truncated)
	}
}

// 正文回显有上限：真实字节照常发完，界面只截一段，且不能把多字节字符切成半个。
func TestSendHTTPTruncatesEchoedBodyAtRuneBoundary(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	// 让第 maxEchoBodyBytes 个字节落在一个三字节字符中间。
	body := strings.Repeat("a", maxEchoBodyBytes-1) + "中文"
	result, pluginError := Send(context.Background(), SendParams{
		Method:       "POST",
		URL:          server.URL,
		BodyText:     body,
		BodyEncoding: "text",
	})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	sentBody := result.Request.Body
	if sentBody == nil || !sentBody.Truncated {
		t.Fatalf("body should be marked truncated: %+v", sentBody)
	}
	if sentBody.Size != int64(len(body)) {
		t.Fatalf("size must reflect the wire body: %d != %d", sentBody.Size, len(body))
	}
	if !utf8.ValidString(sentBody.Text) {
		t.Fatalf("echoed body must stay valid utf-8")
	}
	if len(sentBody.Text) > maxEchoBodyBytes {
		t.Fatalf("echoed body exceeds the limit: %d", len(sentBody.Text))
	}
}

// multipart 的 Content-Type 带随机 boundary：用户填的值被覆盖，回显必须是覆盖后的。
func TestSendHTTPEchoesMultipartContentType(t *testing.T) {
	var wireContentType string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		wireContentType = request.Header.Get("Content-Type")
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	result, pluginError := Send(context.Background(), SendParams{
		Method:       "POST",
		URL:          server.URL,
		BodyEncoding: "multipart",
		Headers:      []values.KeyValue{{Name: "Content-Type", Value: "text/plain"}},
		Multipart: &MultipartBody{
			Fields: []values.KeyValue{{Name: "title", Value: "hello"}},
			Files: []MultipartFile{{
				Name:        "upload",
				FileName:    "note.txt",
				ContentType: "text/plain",
				Base64:      base64.StdEncoding.EncodeToString([]byte("hello multipart file")),
			}},
		},
	})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	if result.Request == nil || !hasHeader(result.Request.Headers, "Content-Type", wireContentType) {
		t.Fatalf("echoed content type does not match wire: %v", result.Request)
	}
	if !strings.HasPrefix(wireContentType, "multipart/form-data; boundary=") {
		t.Fatalf("unexpected wire content type: %q", wireContentType)
	}
	// multipart 只给摘要：字段值 + 文件元数据，不读文件内容。
	multipartBody := result.Request.Body
	if multipartBody == nil || multipartBody.Kind != "multipart" || multipartBody.Multipart == nil {
		t.Fatalf("unexpected body summary: %+v", multipartBody)
	}
	if !hasHeader(multipartBody.Multipart.Fields, "title", "hello") {
		t.Fatalf("missing echoed field: %v", multipartBody.Multipart.Fields)
	}
	if len(multipartBody.Multipart.Files) != 1 {
		t.Fatalf("unexpected files: %v", multipartBody.Multipart.Files)
	}
	file := multipartBody.Multipart.Files[0]
	if file.Name != "upload" || file.FileName != "note.txt" || file.ContentType != "text/plain" {
		t.Fatalf("unexpected file summary: %+v", file)
	}
	if file.Size != int64(len("hello multipart file")) {
		t.Fatalf("unexpected file size: %d", file.Size)
	}
	if multipartBody.Size <= 0 || multipartBody.Size != result.Request.ContentLength {
		t.Fatalf("multipart size must equal content length: %d vs %d", multipartBody.Size, result.Request.ContentLength)
	}
}

// 空字段名不再让整次请求失败：前端允许用户不填，sidecar 统一退回 "file"。
func TestSendHTTPMultipartEmptyPartNameDefaultsToFile(t *testing.T) {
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
		_, _ = writer.Write([]byte(part.FormName()))
	}))
	defer server.Close()

	result, pluginError := Send(context.Background(), SendParams{
		Method:       "POST",
		URL:          server.URL,
		BodyEncoding: "multipart",
		Multipart: &MultipartBody{
			Fields: []values.KeyValue{{Name: "  ", Value: "1"}},
		},
	})
	if pluginError != nil {
		t.Fatalf("unexpected error: %v", pluginError)
	}
	if result.BodyText != "file" {
		t.Fatalf("unexpected part name: %q", result.BodyText)
	}
}

// 文件正常走分块暂存：发送时流式读取、Content-Length 已知（不是 chunked），
// 发送完成后暂存文件被释放；同一字段名可以挂多个文件。
func TestSendHTTPMultipartFromStagedUploads(t *testing.T) {
	store := uploads.NewStore()
	defer store.Close()

	first, firstError := store.Begin("alpha.txt", 5)
	if firstError != nil {
		t.Fatalf("begin failed: %v", firstError)
	}
	if _, err := store.Append(first, base64.StdEncoding.EncodeToString([]byte("alpha"))); err != nil {
		t.Fatalf("append failed: %v", err)
	}
	second, secondError := store.Begin("beta.txt", 4)
	if secondError != nil {
		t.Fatalf("begin failed: %v", secondError)
	}
	if _, err := store.Append(second, base64.StdEncoding.EncodeToString([]byte("beta"))); err != nil {
		t.Fatalf("append failed: %v", err)
	}

	var contentLength int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		contentLength = request.ContentLength
		// 先读原始正文，确认 Content-Length 与实际字节数一致（否则上传会变成 chunked
		// 或被服务端截断），再用同一个 boundary 解析。
		raw, readError := io.ReadAll(request.Body)
		if readError != nil {
			t.Errorf("cannot read request body: %v", readError)
			return
		}
		if int64(len(raw)) != request.ContentLength {
			t.Errorf("Content-Length %d does not match body size %d", request.ContentLength, len(raw))
		}
		boundary := strings.TrimPrefix(request.Header.Get("Content-Type"), "multipart/form-data; boundary=")
		reader := multipart.NewReader(bytes.NewReader(raw), boundary)
		parts := make([]string, 0, 2)
		for {
			part, partError := reader.NextPart()
			if partError == io.EOF {
				break
			}
			if partError != nil {
				t.Errorf("cannot read multipart part: %v", partError)
				return
			}
			data, _ := io.ReadAll(part)
			parts = append(parts, part.FormName()+":"+part.FileName()+"="+string(data))
		}
		_, _ = writer.Write([]byte(strings.Join(parts, ",")))
	}))
	defer server.Close()

	params := SendParams{
		Method:       "POST",
		URL:          server.URL,
		BodyEncoding: "multipart",
		Multipart: &MultipartBody{
			Fields: []values.KeyValue{{Name: "title", Value: "hello"}},
			Files: []MultipartFile{
				{Name: "files", FileName: "alpha.txt", ContentType: "text/plain", UploadID: first},
				{Name: "files", FileName: "beta.txt", ContentType: "text/plain", UploadID: second},
			},
		},
	}
	// 同一个请求经常要连续发送（比如改 URL、改 header 后再试）。发送只能读取
	// 暂存文件，不能把 uploadId 消耗掉，否则第二次会报 Upload has expired。
	for attempt := 1; attempt <= 2; attempt++ {
		result, pluginError := SendWithUploads(context.Background(), params, store)
		if pluginError != nil {
			t.Fatalf("send %d: unexpected error: %v", attempt, pluginError)
		}
		if result.BodyText != "title:=hello,files:alpha.txt=alpha,files:beta.txt=beta" {
			t.Fatalf("send %d: unexpected echo: %q", attempt, result.BodyText)
		}
		if contentLength <= 0 {
			t.Fatalf("send %d: expected a known Content-Length, got %d", attempt, contentLength)
		}
	}
	for _, id := range []string{first, second} {
		if _, statError := store.Stat(id); statError != nil {
			t.Fatalf("expected upload %s to stay available after sending: %v", id, statError)
		}
	}
}

func TestSendHTTPMultipartRejectsInvalidInput(t *testing.T) {
	encode := func(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }
	cases := []struct {
		name   string
		params SendParams
	}{
		{
			name:   "missing multipart body",
			params: SendParams{Method: "POST", URL: "http://127.0.0.1:1", BodyEncoding: "multipart"},
		},
		{
			name: "multipart body with text encoding",
			params: SendParams{
				Method:       "POST",
				URL:          "http://127.0.0.1:1",
				BodyEncoding: "text",
				Multipart:    &MultipartBody{Fields: []values.KeyValue{{Name: "a", Value: "1"}}},
			},
		},
		{
			name: "invalid base64",
			params: SendParams{
				Method:       "POST",
				URL:          "http://127.0.0.1:1",
				BodyEncoding: "multipart",
				Multipart:    &MultipartBody{Files: []MultipartFile{{Name: "upload", FileName: "a.txt", Base64: "!!!"}}},
			},
		},
		{
			name: "line break in file name",
			params: SendParams{
				Method:       "POST",
				URL:          "http://127.0.0.1:1",
				BodyEncoding: "multipart",
				Multipart:    &MultipartBody{Files: []MultipartFile{{Name: "upload", FileName: "bad\r\nname.txt", Base64: encode("x")}}},
			},
		},
		{
			name: "too many files",
			params: SendParams{
				Method:       "POST",
				URL:          "http://127.0.0.1:1",
				BodyEncoding: "multipart",
				Multipart:    &MultipartBody{Files: manyMultipartFiles(maxMultipartFiles+1, encode("x"))},
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, pluginError := Send(context.Background(), testCase.params)
			if pluginError == nil {
				t.Fatal("expected an invalid params error")
			}
			if pluginError.Code != apperr.CodeInvalidParams {
				t.Fatalf("unexpected error code: %d (%s)", pluginError.Code, pluginError.Message)
			}
		})
	}
}

func manyMultipartFiles(count int, base64Content string) []MultipartFile {
	files := make([]MultipartFile, 0, count)
	for index := 0; index < count; index++ {
		files = append(files, MultipartFile{
			Name:     "upload",
			FileName: "file.txt",
			Base64:   base64Content,
		})
	}
	return files
}

// headerValues 取出某个头名的全部回显值（大小写不敏感），用于断言"这个头到底
// 在不在实际请求里"。
func headerValues(entries []values.KeyValue, name string) []string {
	found := make([]string, 0, 1)
	for _, entry := range entries {
		if strings.EqualFold(entry.Name, name) {
			found = append(found, entry.Value)
		}
	}
	return found
}

// 非法头名必须在参数边界被拒绝：交给 client.Do 只会得到
// "net/http: invalid header field name"，并被 httpTransportError 误判成 network。
func TestSendRejectsInvalidHeaderNames(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	invalid := []struct {
		label string
		name  string
	}{
		{label: "space", name: "Bad Header"},
		{label: "newline", name: "X\nY"},
		{label: "colon", name: "X:Y"},
		{label: "empty", name: ""},
	}
	for _, testCase := range invalid {
		t.Run(testCase.label, func(t *testing.T) {
			_, failure := Send(context.Background(), SendParams{
				Method:  "GET",
				URL:     server.URL,
				Headers: []values.KeyValue{{Name: testCase.name, Value: "x"}},
			})
			if failure == nil {
				t.Fatalf("header name %q should be rejected", testCase.name)
			}
			if failure.Code != apperr.CodeInvalidParams {
				t.Fatalf("header name %q: code = %d, want %d", testCase.name, failure.Code, apperr.CodeInvalidParams)
			}
			if failure.Kind != apperr.KindInvalid {
				t.Fatalf("header name %q: kind = %q, want %q", testCase.name, failure.Kind, apperr.KindInvalid)
			}
		})
	}

	// 对照组：合法 token 不能被误杀，Host 仍然走覆盖请求目标的路径。
	valid := []struct {
		label string
		name  string
	}{
		{label: "token", name: "X-Trace"},
		{label: "host", name: "Host"},
	}
	for _, testCase := range valid {
		t.Run(testCase.label, func(t *testing.T) {
			value := "trace-1"
			if testCase.name == "Host" {
				value = "override.example"
			}
			result, failure := Send(context.Background(), SendParams{
				Method:  "GET",
				URL:     server.URL,
				Headers: []values.KeyValue{{Name: testCase.name, Value: value}},
			})
			if failure != nil {
				t.Fatalf("header name %q should be accepted: %v", testCase.name, failure)
			}
			if result.Request == nil || !hasHeader(result.Request.Headers, testCase.name, value) {
				t.Fatalf("header %q is missing from the sent request: %v", testCase.name, result.Request)
			}
		})
	}
}

// 非 UTF-8 正文必须按 charset 转成 UTF-8 再展示：直接 string(data) 会把 GBK/
// GB18030/Latin-1 的中文与重音字符变成 U+FFFD。
func TestSendDecodesNonUTF8TextBodies(t *testing.T) {
	const chinese = "中文测试"
	const accents = "café crème"

	encodeWith := func(encoder *encoding.Encoder, text string) []byte {
		encoded, err := encoder.Bytes([]byte(text))
		if err != nil {
			t.Fatalf("cannot encode %q: %v", text, err)
		}
		return encoded
	}
	bomPayload := append([]byte{0xef, 0xbb, 0xbf}, []byte(chinese)...)

	cases := []struct {
		label       string
		contentType string
		payload     []byte
		want        string
	}{
		{label: "gbk", contentType: "text/plain; charset=gbk", payload: encodeWith(simplifiedchinese.GBK.NewEncoder(), chinese), want: chinese},
		{label: "gb18030", contentType: "text/plain; charset=gb18030", payload: encodeWith(simplifiedchinese.GB18030.NewEncoder(), chinese), want: chinese},
		{label: "latin-1", contentType: "text/plain; charset=iso-8859-1", payload: encodeWith(charmap.ISO8859_1.NewEncoder(), accents), want: accents},
		{label: "utf-8", contentType: "text/plain; charset=utf-8", payload: []byte(chinese), want: chinese},
		// 带 BOM 但没有 charset 声明：靠 BOM 嗅探出 UTF-8，展示时 BOM 不能留在正文里。
		{label: "utf-8 bom", contentType: "text/plain", payload: bomPayload, want: chinese},
	}
	for _, testCase := range cases {
		t.Run(testCase.label, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.Header().Set("Content-Type", testCase.contentType)
				_, _ = writer.Write(testCase.payload)
			}))
			defer server.Close()

			result, failure := Send(context.Background(), SendParams{Method: "GET", URL: server.URL})
			if failure != nil {
				t.Fatalf("unexpected error: %v", failure)
			}
			if result.BodyKind != "text" {
				t.Fatalf("bodyKind = %q, want text", result.BodyKind)
			}
			if result.BodyText != testCase.want {
				t.Fatalf("bodyText = %q, want %q", result.BodyText, testCase.want)
			}
			if !utf8.ValidString(result.BodyText) {
				t.Fatalf("bodyText must be valid utf-8: %q", result.BodyText)
			}
		})
	}

	// 非文本类型即使字节"像文本"也不能按编码硬解：必须保留原始字节给 base64。
	t.Run("binary untouched", func(t *testing.T) {
		payload := encodeWith(simplifiedchinese.GBK.NewEncoder(), chinese)
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "application/octet-stream")
			_, _ = writer.Write(payload)
		}))
		defer server.Close()

		result, failure := Send(context.Background(), SendParams{Method: "GET", URL: server.URL})
		if failure != nil {
			t.Fatalf("unexpected error: %v", failure)
		}
		if result.BodyKind != "binary" {
			t.Fatalf("bodyKind = %q, want binary", result.BodyKind)
		}
		decoded, err := base64.StdEncoding.DecodeString(result.BodyBase64)
		if err != nil || !bytes.Equal(decoded, payload) {
			t.Fatalf("binary body must round-trip through base64: %v", err)
		}
	})
}

// 没被透明解压的压缩响应不能当文本：deflate/br，以及用户手填 Accept-Encoding
// 导致 Go 不解压 gzip 时，正文仍是压缩字节，按 text 展示会得到一堆乱码。
func TestSendCompressedResponses(t *testing.T) {
	payload := []byte(`{"ok":true,"note":"compressed"}`)

	var deflated bytes.Buffer
	deflateWriter, err := flate.NewWriter(&deflated, flate.DefaultCompression)
	if err != nil {
		t.Fatalf("cannot build deflate payload: %v", err)
	}
	if _, err := deflateWriter.Write(payload); err != nil {
		t.Fatalf("cannot write deflate payload: %v", err)
	}
	if err := deflateWriter.Close(); err != nil {
		t.Fatalf("cannot close deflate payload: %v", err)
	}

	var gzipped bytes.Buffer
	gzipWriter := gzip.NewWriter(&gzipped)
	if _, err := gzipWriter.Write(payload); err != nil {
		t.Fatalf("cannot write gzip payload: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("cannot close gzip payload: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/deflate":
			writer.Header().Set("Content-Encoding", "deflate")
			_, _ = writer.Write(deflated.Bytes())
		case "/gzip":
			writer.Header().Set("Content-Encoding", "gzip")
			_, _ = writer.Write(gzipped.Bytes())
		default:
			_, _ = writer.Write(payload)
		}
	}))
	defer server.Close()

	t.Run("deflate stays binary", func(t *testing.T) {
		result, failure := Send(context.Background(), SendParams{Method: "GET", URL: server.URL + "/deflate"})
		if failure != nil {
			t.Fatalf("unexpected error: %v", failure)
		}
		if result.BodyKind != "binary" {
			t.Fatalf("bodyKind = %q, want binary", result.BodyKind)
		}
		if result.ContentEncoding != "deflate" {
			t.Fatalf("contentEncoding = %q, want deflate", result.ContentEncoding)
		}
		decoded, decodeError := base64.StdEncoding.DecodeString(result.BodyBase64)
		if decodeError != nil || !bytes.Equal(decoded, deflated.Bytes()) {
			t.Fatalf("compressed bytes must round-trip unchanged: %v", decodeError)
		}
		if result.BodyText != "" {
			t.Fatalf("compressed body must not be rendered as text: %q", result.BodyText)
		}
	})

	t.Run("gzip is transparently decoded", func(t *testing.T) {
		result, failure := Send(context.Background(), SendParams{Method: "GET", URL: server.URL + "/gzip"})
		if failure != nil {
			t.Fatalf("unexpected error: %v", failure)
		}
		// Go 只在"自己加的 Accept-Encoding"时透明解压，并会把 Content-Encoding 删掉。
		if result.BodyKind != "text" || result.BodyText != string(payload) {
			t.Fatalf("body = %q (%s), want the decoded json", result.BodyText, result.BodyKind)
		}
		if result.ContentEncoding != "" {
			t.Fatalf("contentEncoding = %q, want empty after transparent decompression", result.ContentEncoding)
		}
	})

	t.Run("manual accept-encoding stays binary", func(t *testing.T) {
		result, failure := Send(context.Background(), SendParams{
			Method:  "GET",
			URL:     server.URL + "/gzip",
			Headers: []values.KeyValue{{Name: "Accept-Encoding", Value: "gzip"}},
		})
		if failure != nil {
			t.Fatalf("unexpected error: %v", failure)
		}
		if result.BodyKind != "binary" {
			t.Fatalf("bodyKind = %q, want binary", result.BodyKind)
		}
		if result.ContentEncoding != "gzip" {
			t.Fatalf("contentEncoding = %q, want gzip", result.ContentEncoding)
		}
		decoded, decodeError := base64.StdEncoding.DecodeString(result.BodyBase64)
		if decodeError != nil {
			t.Fatalf("body is not valid base64: %v", decodeError)
		}
		reader, gzipError := gzip.NewReader(bytes.NewReader(decoded))
		if gzipError != nil {
			t.Fatalf("body is not gzip data: %v", gzipError)
		}
		inflated, readError := io.ReadAll(reader)
		_ = reader.Close()
		if readError != nil || !bytes.Equal(inflated, payload) {
			t.Fatalf("gzip body must round-trip through the base64 bytes: %v", readError)
		}
	})
}

// bodyEncoding 为 none 是用户明确的"不要正文"：残留的 bodyText 不能偷偷发出去。
// 空字符串保持旧行为（没有显式选择，按文本发送）以兼容旧调用。
func TestSendNoneBodyEncodingSendsNoBody(t *testing.T) {
	var received atomic.Int64
	var contentLength atomic.Int64
	var transferEncoding atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		received.Store(int64(len(body)))
		contentLength.Store(request.ContentLength)
		transferEncoding.Store(request.TransferEncoding)
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	result, failure := Send(context.Background(), SendParams{
		Method:       "POST",
		URL:          server.URL,
		BodyEncoding: "none",
		BodyText:     `{"should":"not be sent"}`,
	})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if got := received.Load(); got != 0 {
		t.Fatalf("server received %d body bytes, want 0", got)
	}
	if got := contentLength.Load(); got != 0 {
		t.Fatalf("server saw Content-Length %d, want 0", got)
	}
	if encodings, _ := transferEncoding.Load().([]string); len(encodings) != 0 {
		t.Fatalf("unexpected transfer encoding: %v", encodings)
	}
	if result.Request == nil || result.Request.ContentLength != 0 {
		t.Fatalf("sent request must report an empty body: %+v", result.Request)
	}
	if result.Request.Body == nil || result.Request.Body.Kind != "empty" {
		t.Fatalf("sent body kind = %+v, want empty", result.Request.Body)
	}
	if result.Request.Body.Text != "" {
		t.Fatalf("empty body must not echo text: %q", result.Request.Body.Text)
	}

	// 兼容路径：encoding 留空时仍按文本发送 bodyText。
	received.Store(-1)
	if _, legacyError := Send(context.Background(), SendParams{
		Method:   "POST",
		URL:      server.URL,
		BodyText: "legacy",
	}); legacyError != nil {
		t.Fatalf("unexpected error for the legacy body: %v", legacyError)
	}
	if got := received.Load(); got != int64(len("legacy")) {
		t.Fatalf("legacy body changed: server received %d bytes, want %d", got, len("legacy"))
	}
}

// "实际请求"面板只能展示真正上线的东西：用户手填的 Content-Length /
// Transfer-Encoding 不会由 net/http 发送，回显它们等于给用户看假值。
func TestSendEchoesRealContentLengthOnly(t *testing.T) {
	var received atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		received.Store(int64(len(body)))
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	forged := []values.KeyValue{
		{Name: "Content-Length", Value: "999"},
		{Name: "Transfer-Encoding", Value: "chunked"},
	}
	result, failure := Send(context.Background(), SendParams{
		Method:   "POST",
		URL:      server.URL,
		Headers:  forged,
		BodyText: "abc",
	})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if sent := result.Request; sent == nil {
		t.Fatal("sent request is missing")
	}
	if got := result.Request.ContentLength; got != int64(len("abc")) {
		t.Fatalf("contentLength = %d, want %d", got, len("abc"))
	}
	if got := received.Load(); got != int64(len("abc")) {
		t.Fatalf("server received %d bytes, want %d", got, len("abc"))
	}
	lengths := headerValues(result.Request.Headers, "Content-Length")
	if len(lengths) != 1 || lengths[0] != strconv.Itoa(len("abc")) {
		t.Fatalf("Content-Length entries = %v, want exactly [3]", lengths)
	}
	if transfer := headerValues(result.Request.Headers, "Transfer-Encoding"); len(transfer) != 0 {
		t.Fatalf("Transfer-Encoding must not be echoed: %v", transfer)
	}
}

// 重定向超限不是网络故障：必须分类成 tooManyRedirects，并在消息里带上限值，
// 前端才能给出"提高上限或关闭跟随"的提示。
func TestSendRedirectLimit(t *testing.T) {
	newRedirectServer := func(hops int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			index, _ := strconv.Atoi(strings.TrimPrefix(request.URL.Path, "/hop/"))
			if index >= hops {
				_, _ = writer.Write([]byte("done"))
				return
			}
			http.Redirect(writer, request, fmt.Sprintf("/hop/%d", index+1), http.StatusFound)
		}))
	}

	t.Run("ten hops are followed", func(t *testing.T) {
		server := newRedirectServer(10)
		defer server.Close()

		result, failure := Send(context.Background(), SendParams{Method: "GET", URL: server.URL + "/hop/0"})
		if failure != nil {
			t.Fatalf("unexpected error after 10 redirects: %v", failure)
		}
		if result.Status != http.StatusOK || result.BodyText != "done" {
			t.Fatalf("unexpected result: %d %q", result.Status, result.BodyText)
		}
		if len(result.Redirects) != 10 {
			t.Fatalf("redirect chain length = %d, want 10", len(result.Redirects))
		}
	})

	t.Run("eleven hops are rejected", func(t *testing.T) {
		server := newRedirectServer(11)
		defer server.Close()

		_, failure := Send(context.Background(), SendParams{Method: "GET", URL: server.URL + "/hop/0"})
		if failure == nil {
			t.Fatal("expected the redirect limit to trigger")
		}
		if failure.Kind != apperr.KindTooManyRedirects {
			t.Fatalf("kind = %q, want %q (%s)", failure.Kind, apperr.KindTooManyRedirects, failure.Message)
		}
		if failure.Code != apperr.CodeUpstream {
			t.Fatalf("code = %d, want %d", failure.Code, apperr.CodeUpstream)
		}
		if !strings.Contains(failure.Message, strconv.Itoa(defaultMaxRedirects)) {
			t.Fatalf("message %q should mention the limit %d", failure.Message, defaultMaxRedirects)
		}
	})
}

// ---------------------------------------------------------------- TRACE / CONNECT

// TRACE 只是普通动词：后端按 token 校验后原样发出，响应按常规处理。
func TestSendTraceMethod(t *testing.T) {
	seen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requestLine := request.Method + " " + request.RequestURI
		seen <- requestLine
		writer.Header().Set("Content-Type", "text/plain")
		_, _ = writer.Write([]byte("echo:" + requestLine))
	}))
	defer server.Close()

	result, failure := Send(context.Background(), SendParams{Method: "TRACE", URL: server.URL + "/trace"})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if got := <-seen; got != "TRACE /trace" {
		t.Fatalf("server saw %q, want %q", got, "TRACE /trace")
	}
	if result.Status != http.StatusOK || result.BodyText != "echo:TRACE /trace" {
		t.Fatalf("unexpected result: %d %q", result.Status, result.BodyText)
	}
	if result.Request == nil || result.Request.Method != "TRACE" {
		t.Fatalf("sent request should report TRACE: %+v", result.Request)
	}
}

// CONNECT 的权威形式（URL 没有路径）必须写成 "CONNECT host:port"，
// 而不是往请求行里塞一个路径；Go 服务端会把 authority 放进 URL.Host。
func TestSendConnectMethodAuthorityForm(t *testing.T) {
	seen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		seen <- request.Method + " " + request.RequestURI
		if request.URL.Path != "" {
			t.Errorf("authority-form CONNECT should not carry a path, got %q", request.URL.Path)
		}
		// 2xx CONNECT 下这段内容属于隧道数据，客户端不会当正文读取。
		writer.Header().Set("Content-Type", "text/plain")
		_, _ = writer.Write([]byte("established"))
	}))
	defer server.Close()

	result, failure := Send(context.Background(), SendParams{Method: "CONNECT", URL: server.URL})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	want := "CONNECT " + strings.TrimPrefix(server.URL, "http://")
	if got := <-seen; got != want {
		t.Fatalf("server saw %q, want %q", got, want)
	}
	if result.Status != http.StatusOK {
		t.Fatalf("unexpected status: %d", result.Status)
	}
	// 2xx CONNECT 之后连接就是隧道，响应里没有可读的 HTTP 正文。
	if result.BodyKind != "empty" || result.BodyText != "" {
		t.Fatalf("tunnel response should have no body: kind=%s text=%q", result.BodyKind, result.BodyText)
	}
	if result.Request == nil || result.Request.Method != "CONNECT" {
		t.Fatalf("sent request should report CONNECT: %+v", result.Request)
	}
}

// 带路径的 CONNECT（net/rpc 风格）走普通请求行，和自定义方法一样处理。
func TestSendConnectMethodWithPath(t *testing.T) {
	seen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		seen <- request.Method + " " + request.RequestURI
		writer.Header().Set("Content-Type", "text/plain")
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	result, failure := Send(context.Background(), SendParams{Method: "CONNECT", URL: server.URL + "/rpc"})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if got := <-seen; got != "CONNECT /rpc" {
		t.Fatalf("server saw %q, want %q", got, "CONNECT /rpc")
	}
	if result.Status != http.StatusOK || result.BodyKind != "empty" {
		t.Fatalf("unexpected result: %d %q", result.Status, result.BodyKind)
	}
}

// 非 2xx 的 CONNECT 仍是普通 HTTP 响应：错误页必须照常读出来，
// 用户才能看到服务端为什么拒绝（405/407 等）。
func TestSendConnectMethodKeepsNon2xxBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = writer.Write([]byte(`{"error":"CONNECT not allowed"}`))
	}))
	defer server.Close()

	result, failure := Send(context.Background(), SendParams{Method: "CONNECT", URL: server.URL})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if result.Status != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", result.Status)
	}
	if result.BodyKind != "text" || !strings.Contains(result.BodyText, "CONNECT not allowed") {
		t.Fatalf("error body should be readable: kind=%s text=%q", result.BodyKind, result.BodyText)
	}
}

// 2xx 的 CONNECT 表示隧道已建立，响应没有正文。真实代理会保持连接打开，
// 这里必须立刻返回状态与响应头，不能等到超时（旧实现会一直 ReadAll 到超时）。
func TestSendConnectTunnelDoesNotWaitForBody(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodConnect {
			t.Errorf("method = %s, want CONNECT", request.Method)
		}
		hijacker, ok := writer.(http.Hijacker)
		if !ok {
			t.Error("response writer does not support hijacking")
			return
		}
		conn, buffer, err := hijacker.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		// 与真实代理一致：只有状态行，没有 Content-Length，随后保持隧道打开。
		_, _ = buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		_ = buffer.Flush()
		<-release
	}))
	defer server.Close()
	// LIFO：先放行 handler，server.Close 才不会一直等在途请求。
	defer close(release)

	started := time.Now()
	result, failure := Send(context.Background(), SendParams{
		Method:    "CONNECT",
		URL:       server.URL,
		TimeoutMs: 5000,
	})
	elapsed := time.Since(started)

	if failure != nil {
		t.Fatalf("CONNECT tunnel reported %v after %v", failure, elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("CONNECT tunnel waited %v for a body; a 2xx CONNECT has none", elapsed)
	}
	if result.Status != http.StatusOK || result.BodyKind != "empty" {
		t.Fatalf("unexpected tunnel result: status=%d kind=%s", result.Status, result.BodyKind)
	}
	if result.SizeBytes != 0 || result.BodyText != "" {
		t.Fatalf("tunnel response should have no body: size=%d text=%q", result.SizeBytes, result.BodyText)
	}
}
