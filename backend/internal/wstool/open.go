package wstool

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/httptool"
	"github.com/jlian/dbx-plugin-api-tester/internal/streamq"
)

// wireManagedHeaders 是握手报文里由库/传输层自己写入的头。
//
// 用户填了也发不出去：Sec-WebSocket-Key 由 Dialer 随机生成，Version/Upgrade/
// Connection 是握手的固定字段。静默接受会让"实际请求"面板展示假值，所以直接
// 在参数边界拒绝。Host 同理（由 URL 决定），子协议必须走独立字段。
var wireManagedHeaders = map[string]bool{
	"sec-websocket-key":        true,
	"sec-websocket-version":    true,
	"sec-websocket-extensions": true,
	"sec-websocket-protocol":   true,
	"sec-websocket-accept":     true,
	"upgrade":                  true,
	"connection":               true,
	"host":                     true,
	"content-length":           true,
	"transfer-encoding":        true,
}

// Open 建立一条 WebSocket 会话。
//
// ctx 只约束"连接 + 握手"：握手成功后连接不再跟着请求 context 走，生命周期由
// 会话自己管理（空闲/时长/关闭）。release 由会话接管，关闭或回收时调用一次，
// 用来注销 inflight 里的请求记录——提前 release 会 cancel 请求 context，
// 把刚建好的连接一起带走（SSE 实现时踩过这个坑）。
func (m *Manager) Open(ctx context.Context, params OpenParams, release func()) (*OpenResult, *apperr.Error) {
	target, failure := validateOpenParams(params)
	if failure != nil {
		return nil, failure
	}
	idleTimeout, failure := durationParam(params.IdleTimeoutMs, defaultIdleTimeout, minIdleTimeout, maxIdleTimeout, "idleTimeoutMs")
	if failure != nil {
		return nil, failure
	}
	maxDuration, failure := durationParam(params.MaxDurationMs, defaultMaxDuration, minMaxDuration, maxMaxDuration, "maxDurationMs")
	if failure != nil {
		return nil, failure
	}

	// 并发名额在 dial 之前占：握手可能要几十秒，等建完再数会让上限形同虚设。
	if failure := m.reserve(); failure != nil {
		return nil, failure
	}
	reserved := true
	defer func() {
		if reserved {
			m.unreserve()
		}
	}()

	header := http.Header{}
	for _, entry := range params.Headers {
		header.Add(strings.TrimSpace(entry.Name), entry.Value)
	}

	timeout := params.Timeout()
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialer := &websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: timeout,
		Subprotocols:     target.subprotocols,
		// 调试器要看真实字节：v1 不协商 permessage-deflate，
		// 协商结果（extensions）仍然照实带回界面。
		EnableCompression: false,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: params.SkipTLSVerify,
		},
	}

	started := time.Now()
	conn, response, err := dialer.DialContext(dialCtx, target.url.String(), header)
	elapsed := time.Since(started)
	if err != nil {
		if response != nil && response.Body != nil {
			defer response.Body.Close()
		}
		return nil, handshakeFailure(response, err)
	}
	if response != nil && response.Body != nil {
		defer response.Body.Close()
	}

	// gorilla 只记录服务端选的子协议，不校验它是否在请求列表里；服务端选了
	// 没请求过的协议属于协议违例，必须自己拦一次，否则界面会显示一个假的协商结果。
	if selected := conn.Subprotocol(); selected != "" && !containsString(target.subprotocols, selected) {
		_ = conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseProtocolError, "unrequested subprotocol"),
			time.Now().Add(writeTimeout),
		)
		_ = conn.Close()
		return nil, apperr.Upstream(apperr.KindProtocol, "Server selected unrequested subprotocol %q", selected).
			WithDetails(map[string]any{"subprotocol": selected})
	}

	now := m.now()
	current := &session{
		id:           newID(),
		conn:         conn,
		queue:        streamq.NewWithPolicy[Message](maxQueueEvents, maxQueueBytes, streamq.Pause),
		now:          m.now,
		started:      now,
		requestID:    strings.TrimSpace(params.RequestID),
		lastActive:   now,
		idleTimeout:  idleTimeout,
		maxDuration:  maxDuration,
		done:         make(chan struct{}),
		readDone:     make(chan struct{}),
		state:        stateOpen,
		onClose:      release,
		pingInterval: pingInterval,
		readIdle:     readIdle,
	}
	if failure := m.register(current); failure != nil {
		_ = conn.Close()
		return nil, failure
	}
	reserved = false

	current.startReadLoop()
	current.startHeartbeat()

	result := &OpenResult{
		StreamID:    current.id,
		Status:      http.StatusSwitchingProtocols,
		StatusText:  http.StatusText(http.StatusSwitchingProtocols),
		Headers:     httptool.HeaderEntries(responseHeader(response)),
		Subprotocol: conn.Subprotocol(),
		Extensions:  extensionList(responseHeader(response)),
		URL:         target.url.String(),
		ElapsedMs:   elapsed.Milliseconds(),
	}
	return result, nil
}

// parsedTarget 是校验通过后的握手目标。
type parsedTarget struct {
	url          *url.URL
	subprotocols []string
}

// validateOpenParams 在参数边界把 URL / 头 / 子协议全部收敛掉。
//
// 这些错误必须在 dial 之前返回 -32602：留到网络层只会得到
// "websocket: bad handshake" 这种既没有 kind、也指不出是哪一行填错的错误。
func validateOpenParams(params OpenParams) (*parsedTarget, *apperr.Error) {
	raw := strings.TrimSpace(params.URL)
	if raw == "" {
		return nil, apperr.Invalid("URL is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, apperr.Invalid("Invalid WebSocket URL: %s", err.Error())
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "ws" && scheme != "wss" {
		if scheme == "http" || scheme == "https" {
			return nil, apperr.Invalid("WebSocket URL must start with ws:// or wss://, not %s://", scheme)
		}
		return nil, apperr.Invalid("Unsupported WebSocket URL scheme %q; use ws:// or wss://", parsed.Scheme)
	}
	if parsed.Host == "" {
		return nil, apperr.Invalid("WebSocket URL must include a host")
	}
	if parsed.User != nil {
		// 用户名密码在 WS URI 里没有标准含义，gorilla 也会直接拒绝。
		return nil, apperr.Invalid("WebSocket URL must not contain credentials; use an Authorization header")
	}

	for _, entry := range params.Headers {
		if failure := httptool.ValidateHeader(entry); failure != nil {
			return nil, failure
		}
		name := strings.ToLower(strings.TrimSpace(entry.Name))
		if wireManagedHeaders[name] {
			return nil, apperr.Invalid("Header %q is managed by the WebSocket handshake and cannot be set", entry.Name)
		}
	}

	subprotocols := make([]string, 0, len(params.Subprotocols))
	seen := make(map[string]bool, len(params.Subprotocols))
	for _, value := range params.Subprotocols {
		name := strings.TrimSpace(value)
		if name == "" {
			continue
		}
		if !validToken(name) {
			return nil, apperr.Invalid("Invalid subprotocol %q", name)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		subprotocols = append(subprotocols, name)
	}

	return &parsedTarget{url: parsed, subprotocols: subprotocols}, nil
}

// handshakeFailure 把握手失败翻译成带 details 的错误。
//
// 状态码优先于传输层错误：401/403 的正文里往往写着"token 过期"或"origin 不允许"，
// 这类信息比 "bad handshake" 有用得多。非 101 的成功响应（例如代理回了 200）
// 归 protocol，提示用户去查地址与代理，而不是去查证书。
func handshakeFailure(response *http.Response, err error) *apperr.Error {
	if response != nil {
		status := response.StatusCode
		details := map[string]any{
			"status":  status,
			"headers": httptool.HeaderEntries(response.Header),
		}
		if preview := readBodyPreview(response.Body); preview != "" {
			details["bodyPreview"] = preview
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return apperr.Upstream(apperr.KindAuth, "Handshake rejected with HTTP %d %s", status, http.StatusText(status)).
				WithDetails(details)
		}
		if status != http.StatusSwitchingProtocols {
			return apperr.Upstream(apperr.KindProtocol, "Server rejected the WebSocket upgrade (HTTP %d %s)", status, http.StatusText(status)).
				WithDetails(details)
		}
	}

	if errors.Is(err, websocket.ErrBadHandshake) {
		return apperr.Upstream(apperr.KindProtocol, "Server rejected the WebSocket upgrade")
	}
	if classified := httptool.ClassifyTransportError(err); classified != nil {
		return classified
	}
	return apperr.Upstream(apperr.KindConnection, "%s", err.Error())
}

// readBodyPreview 读取握手失败响应体的摘要；读不出来就当没有。
func readBodyPreview(body io.Reader) string {
	if body == nil {
		return ""
	}
	data, _ := io.ReadAll(io.LimitReader(body, handshakeBodyPreview))
	return strings.TrimSpace(string(data))
}

// extensionList 把 Sec-WebSocket-Extensions 拆成条目，供界面展示协商结果。
func extensionList(header http.Header) []string {
	value := strings.TrimSpace(header.Get("Sec-WebSocket-Extensions"))
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	extensions := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			extensions = append(extensions, trimmed)
		}
	}
	return extensions
}

// validToken 按 RFC 7230 的 token 规则校验子协议名。
func validToken(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		switch {
		case character >= 'a' && character <= 'z',
			character >= 'A' && character <= 'Z',
			character >= '0' && character <= '9':
			continue
		}
		switch character {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		}
		return false
	}
	return true
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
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

// responseHeader 容错取握手响应头：成功路径上 gorilla 一定会给 response，
// 但这里不假设库的内部行为，缺了就不展示头而不是 panic。
func responseHeader(response *http.Response) http.Header {
	if response == nil {
		return http.Header{}
	}
	return response.Header
}
