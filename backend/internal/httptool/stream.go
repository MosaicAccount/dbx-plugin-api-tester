package httptool

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// StreamResponse 是一次已经建立、正文尚未读取的 HTTP 响应。
//
// 它只负责"把请求发出去并拿到响应头"：TLS、代理、重定向、请求头、正文上传
// 全部复用 prepare 的结果，流式协议（SSE）只需要从 Body 里增量读。
//
// 调用方必须调用 Close；Close 之前不要提前 cleanup，否则连接池里的空闲连接
// 会被清掉（正在读的那条不受影响，但没有必要）。
type StreamResponse struct {
	Status      int
	StatusText  string
	HTTPVersion string
	URL         string
	Header      http.Header
	ContentType string
	Redirects   []Redirect
	Request     *SentRequest
	Elapsed     time.Duration
	Body        io.ReadCloser

	response *http.Response
	plan     *requestPlan
}

// OpenStream 发送请求并只等到响应头。
//
// 与 Send 的差别只有超时语义：这里不设 client.Timeout（它覆盖到正文读完，
// 会把长连接掐断），改为 transport.ResponseHeaderTimeout = params.TimeoutMs。
// 因此 params.TimeoutMs 表示"连接 + 等响应头"的上限，不限制正文持续时间；
// 正文总时长由调用方的 ctx 控制。
func OpenStream(ctx context.Context, params SendParams, uploads UploadResolver) (*StreamResponse, *apperr.Error) {
	plan, failure := prepare(ctx, params, uploads, prepareOptions{stream: true})
	if failure != nil {
		return nil, failure
	}

	response, failure := plan.do(ctx)
	if failure != nil {
		plan.cleanup()
		return nil, failure
	}

	return &StreamResponse{
		Status:      response.StatusCode,
		StatusText:  statusText(response),
		HTTPVersion: response.Proto,
		URL:         response.Request.URL.String(),
		Header:      response.Header,
		ContentType: response.Header.Get("Content-Type"),
		Redirects:   plan.redirects,
		Request:     plan.sent,
		Elapsed:     time.Since(plan.started),
		Body:        response.Body,
		response:    response,
		plan:        plan,
	}, nil
}

// Meta 把已经拿到的响应头整理成普通 SendResult。
//
// 用于"这个响应其实是事件流"的场景：界面需要状态码、响应头和实际请求，
// 但不该把正文读出来。BodyKind 固定为 stream，提醒调用方这里没有正文。
func (r *StreamResponse) Meta() *SendResult {
	return &SendResult{
		Status:      r.Status,
		StatusText:  r.StatusText,
		HTTPVersion: r.HTTPVersion,
		URL:         r.URL,
		Request:     r.Request,
		Headers:     r.HeaderEntries(),
		BodyKind:    "stream",
		ContentType: r.ContentType,
		ElapsedMs:   r.Elapsed.Milliseconds(),
		Redirects:   r.Redirects,
		ReceivedAt:  time.Now().UTC().Format(time.RFC3339),
	}
}

// Collect 把正文按普通 HTTP 响应读完并返回，用于"服务端返回的不是事件流"时
// 降级展示。读完由调用方负责 Close。
func (r *StreamResponse) Collect(ctx context.Context, maxBody int) (*SendResult, *apperr.Error) {
	if r == nil || r.plan == nil || r.response == nil {
		return nil, apperr.Internal("Stream response is not initialized")
	}
	limit := values.ClampInt(maxBody, defaultMaxBodyBytes, 1024, maxBodyBytesLimit)
	return r.plan.finish(ctx, r.response, limit)
}

// HeaderEntries 把响应头转成界面用的键值对，与 SendResult.Headers 同形。
func (r *StreamResponse) HeaderEntries() []values.KeyValue {
	return HeaderEntries(r.Header)
}

// ClassifyTransportError 复用 HTTP 请求的错误分类。
//
// 流式读取在中途断开时也要给出 timeout / tls / dns / connection 这些 Kind，
// 分类规则只能有一份，否则同一种故障在一次性请求和流里会指向不同的排查方向。
func ClassifyTransportError(err error) *apperr.Error {
	return httpTransportError(err)
}

// Close 关闭正文并回收连接。幂等。
func (r *StreamResponse) Close() error {
	if r == nil {
		return nil
	}
	var first error
	if r.Body != nil {
		// 不把 Body 置空：读协程可能刚启动，还没走到第一次 Read。置空会让它
		// 拿到 nil reader 直接 panic；保留一个已关闭的 reader 只会读出错，
		// 由会话把错误翻译成终态。
		first = r.Body.Close()
	}
	if r.plan != nil {
		r.plan.cleanup()
		r.plan = nil
	}
	return first
}
