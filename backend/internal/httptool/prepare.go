package httptool

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// prepareOptions 决定超时挂在哪一层。
//
// 默认（零值）是"一次性请求"：client.Timeout 覆盖到响应体读完，和以前完全一致。
// stream 用于流式响应（SSE）：client.Timeout 会让长连接在默认 30 秒后被掐断，
// 所以改成只约束到响应头，总时长交给调用方的 context 和会话 TTL。
type prepareOptions struct {
	stream bool
}

// requestPlan 是一次请求的全部准备结果。
//
// Send 与 OpenStream 共用这一份组装逻辑：方法校验、URL 解析、正文计划、TLS/
// 代理/重定向策略、用户请求头都只写一遍。plan 同时持有收尾资源（正文 reader、
// idle 连接、超时 cancel），所有权随 plan 走，避免流式路径提前关掉连接。
type requestPlan struct {
	client      *http.Client
	transport   *http.Transport
	request     *http.Request
	sent        *SentRequest
	redirects   []Redirect
	maxBody     int
	maxRedirect int
	timeout     time.Duration
	started     time.Time
	bodyReader  io.Closer
	cancel      context.CancelFunc
	closed      bool
}

// prepare 组装请求但不发送。
//
// 失败时 plan 为 nil 且内部资源已经收尾；成功后的调用方必须调用 cleanup。
func prepare(ctx context.Context, params SendParams, uploads UploadResolver, options prepareOptions) (*requestPlan, *apperr.Error) {
	method := strings.ToUpper(strings.TrimSpace(params.Method))
	if method == "" {
		method = http.MethodGet
	}
	if !validHTTPMethod(method) {
		return nil, apperr.Invalid("Unsupported HTTP method")
	}

	target, err := parseTargetURL(params.URL)
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}

	body, failure := requestBody(params, uploads)
	if failure != nil {
		return nil, failure
	}

	plan := &requestPlan{
		redirects: make([]Redirect, 0, 2),
		timeout:   params.Timeout(),
		maxBody:   values.ClampInt(params.MaxBodyBytes, defaultMaxBodyBytes, 1024, maxBodyBytesLimit),
	}

	followRedirects := true
	if params.FollowRedirects != nil {
		followRedirects = *params.FollowRedirects
	}
	maxRedirects := params.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}
	if maxRedirects > maxRedirectsLimit {
		maxRedirects = maxRedirectsLimit
	}
	plan.maxRedirect = maxRedirects

	transport := newHTTPTransport(params.SkipTLSVerify)
	if options.stream {
		// 只等响应头：正文是持续的，不能设总超时。
		transport.ResponseHeaderTimeout = plan.timeout
		// ResponseHeaderTimeout 的语义是"写完请求之后"，连接与 TLS 握手不在它的
		// 覆盖范围内。不显式约束的话，连接阶段只能靠克隆自 DefaultTransport 的
		// 30s 拨号超时兜底，而前端对该 RPC 的超时是 timeoutMs + 5s——黑洞端口或
		// 慢 DNS 下用户看到的是桥超时，而不是 kind=timeout。
		//
		// 这里把拨号与 TLS 握手都收敛到同一个 timeout，让语义与 Go 版本无关。
		dialer := &net.Dialer{Timeout: plan.timeout, KeepAlive: 30 * time.Second}
		transport.DialContext = dialer.DialContext
		transport.TLSHandshakeTimeout = plan.timeout
	}
	plan.transport = transport

	client := &http.Client{Transport: transport}
	if !options.stream {
		client.Timeout = plan.timeout
	}
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if !followRedirects {
			return http.ErrUseLastResponse
		}
		if len(via) > maxRedirects {
			// 带上限值：前端提示里要能告诉用户"现在是 10 跳"，而不是只说失败。
			return fmt.Errorf("%w: stopped after %d redirects", errTooManyRedirects, maxRedirects)
		}
		if request.Response != nil {
			plan.redirects = append(plan.redirects, Redirect{
				Status: request.Response.StatusCode,
				URL:    request.URL.String(),
			})
		}
		return nil
	}
	plan.client = client

	requestCtx := ctx
	if !options.stream {
		var cancel context.CancelFunc
		requestCtx, cancel = context.WithTimeout(ctx, plan.timeout)
		plan.cancel = cancel
	}

	bodyReader, err := body.open()
	if err != nil {
		plan.cleanup()
		return nil, apperr.Internal("Cannot build the request body")
	}
	if body.length == 0 {
		// 自定义 reader 不会被 NewRequest 识别成 NoBody；长度 0 时显式换成
		// http.NoBody，避免空正文退化成 chunked 传输。
		_ = bodyReader.Close()
		bodyReader = http.NoBody
	}
	plan.bodyReader = bodyReader

	request, err := http.NewRequestWithContext(requestCtx, method, target.String(), bodyReader)
	if err != nil {
		plan.cleanup()
		return nil, apperr.Invalid("Cannot build the request: " + err.Error())
	}
	// body.open 是自定义 reader，http.NewRequest 推不出长度，必须显式设置，
	// 否则会退化成 chunked 传输（部分服务端/网关不接受上传使用 chunked）。
	request.ContentLength = body.length
	if body.length > 0 {
		request.GetBody = body.open
	}

	userAgentSet, headerFailure := applyUserHeaders(request, params.Headers)
	if headerFailure != nil {
		plan.cleanup()
		return nil, headerFailure
	}
	if !userAgentSet {
		request.Header.Set("User-Agent", "DBX-API-Tester/"+Version())
	}
	// multipart 的 boundary 只有 sidecar 知道：用户手填的 Content-Type 一定对不上，直接覆盖。
	if body.contentType != "" {
		request.Header.Del("Content-Type")
		request.Header.Set("Content-Type", body.contentType)
	}

	plan.request = request
	// 在 client.Do 之前抓：此时头已经补全（User-Agent、真实 boundary 的
	// Content-Type、覆盖的 Host），重定向后 request 会被复制，抓晚了只会拿到第一跳。
	sent := sentRequest(request)
	sent.Body = body.sent
	plan.sent = sent
	plan.started = time.Now()
	return plan, nil
}

// do 发送请求。非流式请求的超时由 plan 的 cancel 控制，流式请求由 transport 的
// 响应头超时和调用方 context 控制；错误分类与以前保持一致。
func (p *requestPlan) do(ctx context.Context) (*http.Response, *apperr.Error) {
	response, err := p.client.Do(p.request)
	if err != nil {
		if failure := contextFailure(ctx); failure != nil {
			return nil, failure
		}
		// 重定向超限要先于通用传输错误判断：它是策略限制，不是网络故障，
		// 分类错了前端就会把用户引到检查 DNS/证书的方向。
		if errors.Is(err, errTooManyRedirects) {
			return nil, apperr.Upstream(
				apperr.KindTooManyRedirects,
				"Stopped after more than %d redirects; raise the limit or disable following redirects",
				p.maxRedirect,
			)
		}
		return nil, httpTransportError(err)
	}
	return response, nil
}

// finish 读完响应体并组装成 SendResult。
//
// 一次性请求与 SSE 的"非事件流降级"都走这里：正文分类、截断、压缩提示只保留
// 一份，避免两条路径给出不同的 bodyKind。
func (p *requestPlan) finish(ctx context.Context, response *http.Response, maxBody int) (*SendResult, *apperr.Error) {
	// 2xx 的 CONNECT 响应表示连接已经切换成隧道：RFC 9110 §9.3.6 规定这种响应
	// 不带正文，服务端也不该发 Content-Length / Transfer-Encoding。真实代理会
	// 保持隧道打开，这里如果继续 ReadAll，就会一直等到对端关闭或超时，把一个
	// 已经成功的 CONNECT 变成 timeout 错误。
	//
	// 状态码不是 2xx 时按普通响应读：405/407 这类错误页正是用户要看的内容。
	tunnel := p.request.Method == http.MethodConnect &&
		response.StatusCode >= 200 && response.StatusCode <= 299

	var data []byte
	var err error
	if !tunnel {
		data, err = io.ReadAll(io.LimitReader(response.Body, int64(maxBody)+1))
		if err != nil {
			if failure := contextFailure(ctx); failure != nil {
				return nil, failure
			}
			return nil, httpTransportError(err)
		}
	}
	truncated := len(data) > maxBody
	if truncated {
		data = data[:maxBody]
	}
	elapsed := time.Since(p.started)

	contentType := response.Header.Get("Content-Type")
	// Content-Encoding 必须带出去：它为真时 bodyKind 一定是 binary，前端据此
	// 告诉用户"这是压缩后的原始字节"，而不是让人对着 base64 猜。
	contentEncoding := contentEncodingLabel(response.Header.Get("Content-Encoding"))
	bodyKind, bodyText := classifyBody(data, contentType, contentEncoding)
	// 协商结果只有响应说得准：HTTP/2 下 request.Proto 仍是 HTTP/1.1。
	p.sent.HTTPVersion = response.Proto
	result := &SendResult{
		Status:          response.StatusCode,
		StatusText:      statusText(response),
		HTTPVersion:     response.Proto,
		URL:             response.Request.URL.String(),
		Request:         p.sent,
		Headers:         HeaderEntries(response.Header),
		BodyKind:        bodyKind,
		ContentType:     contentType,
		ContentEncoding: contentEncoding,
		SizeBytes:       int64(len(data)),
		Truncated:       truncated,
		ElapsedMs:       elapsed.Milliseconds(),
		Redirects:       p.redirects,
		ReceivedAt:      time.Now().UTC().Format(time.RFC3339),
	}
	switch bodyKind {
	case "text":
		result.BodyText = bodyText
	case "binary":
		result.BodyBase64 = base64.StdEncoding.EncodeToString(data)
	}
	return result, nil
}

// cleanup 释放计划占用的资源：正文 reader、idle 连接、非流式请求的超时。
// 幂等；流式响应在 Close 之前不能调用，否则会把连接池里的空闲连接清掉
// （不影响正在读的那条连接，但没必要提前做）。
func (p *requestPlan) cleanup() {
	if p == nil || p.closed {
		return
	}
	p.closed = true
	if p.cancel != nil {
		p.cancel()
	}
	if p.bodyReader != nil {
		_ = p.bodyReader.Close()
	}
	p.transport.CloseIdleConnections()
}
