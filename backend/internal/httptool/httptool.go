package httptool

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding"
	"golang.org/x/text/transform"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

const (
	defaultHTTPTimeoutMs = 30000
	maxHTTPTimeoutMs     = 120000
	defaultMaxBodyBytes  = 3 * 1024 * 1024
	maxBodyBytesLimit    = 4 * 1024 * 1024
	maxRequestBodyBytes  = 4 * 1024 * 1024
	defaultMaxRedirects  = 10
	maxRedirectsLimit    = 20
)

// errTooManyRedirects 是 CheckRedirect 的哨兵错误。
//
// 用哨兵而不是普通 fmt.Errorf：client.Do 会把重定向回调的错误包进 *url.Error，
// 只有 errors.Is 才能稳定识别；否则它会被 httpTransportError 归成 network，
// 让用户以为网络有问题。
var errTooManyRedirects = errors.New("too many redirects")

type SendParams struct {
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	Headers         []values.KeyValue `json:"headers"`
	BodyText        string            `json:"bodyText"`
	BodyBase64      string            `json:"bodyBase64"`
	BodyEncoding    string            `json:"bodyEncoding"`
	Multipart       *MultipartBody    `json:"multipart"`
	TimeoutMs       int               `json:"timeoutMs"`
	FollowRedirects *bool             `json:"followRedirects"`
	MaxRedirects    int               `json:"maxRedirects"`
	SkipTLSVerify   bool              `json:"skipTlsVerify"`
	MaxBodyBytes    int               `json:"maxBodyBytes"`
}

// MultipartBody 是 multipart/form-data 请求体：文本字段 + 文件部件。
//
// 文件内容以 base64 传入（沙箱拿不到本地路径），由 sidecar 在发送时按
// mime/multipart 组装，boundary 与 Content-Type 也在这里生成。
type MultipartBody struct {
	Fields []values.KeyValue `json:"fields"`
	Files  []MultipartFile   `json:"files"`
}

// MultipartFile 是一个文件部件；FileName 是发给服务端的原始文件名。
//
// 文件内容有两种来源：UploadID 指向 sidecar 里已经分块暂存的文件（正常路径，
// 支持大文件）；Base64 是内联内容（保留给旧调用与单元测试，受单请求大小上限约束）。
type MultipartFile struct {
	Name        string `json:"name"`
	FileName    string `json:"fileName"`
	ContentType string `json:"contentType"`
	Base64      string `json:"base64"`
	UploadID    string `json:"uploadId"`
}

// UploadResolver 由 rpc 层注入，用来读取分块暂存的文件。
// 接口放在这里而不是直接依赖 uploads 包，避免 httptool 反向绑定存储实现。
//
// 发送只读取暂存文件，不负责删除：同一个请求经常需要重复发送，文件应一直可用，
// 直到前端显式 abort（移除文件/切换请求）或暂存区按空闲时间回收。
type UploadResolver interface {
	Stat(uploadID string) (int64, *apperr.Error)
	Open(uploadID string) (io.ReadCloser, *apperr.Error)
}

// bodyPlan 是待发送的请求正文：长度已知、可以按需重建（重定向时 GetBody 会再调
// 一次 open），multipart 的临时文件只在新一次 open 时才打开。
type bodyPlan struct {
	contentType string
	length      int64
	open        func() (io.ReadCloser, error)
	// sent 是给界面看的正文摘要（含截断后的正文），在组装正文时一起算好。
	sent *SentBody
}

type multiReadCloser struct {
	io.Reader
	closers []io.Closer
}

func (m *multiReadCloser) Close() error {
	var first error
	for _, closer := range m.closers {
		if err := closer.Close(); err != nil && first == nil {
			first = err
		}
	}
	m.closers = nil
	return first
}

type Redirect struct {
	Status int    `json:"status"`
	URL    string `json:"url"`
}

// SentRequest 是这次真正发出去的那份请求，用来回答"我到底发了什么"。
//
// 只覆盖我们能确定的层：用户填的，加上插件补的 User-Agent、Content-Type、
// Host、Content-Length。Transport 在内部克隆请求之后才追加的 Accept-Encoding、
// Connection 以及 HTTP/2 伪头不在这里——前端会明确说明范围，不编造值。
type SentRequest struct {
	Method        string            `json:"method"`
	URL           string            `json:"url"`
	HTTPVersion   string            `json:"httpVersion"`
	Headers       []values.KeyValue `json:"headers"`
	ContentLength int64             `json:"contentLength"`
	Body          *SentBody         `json:"body,omitempty"`
}

// maxEchoBodyBytes 是回显请求正文的上限。
//
// 这个值要跟着响应穿过 JSON-RPC 再进界面，几 MB 的正文会把整条链路拖慢；
// 超出的部分只标记 truncated，真实字节仍然完整发出去了。
const maxEchoBodyBytes = 64 * 1024

// SentBody 描述实际写进连接的请求体。
//
// Kind 的取值与响应侧保持一致（empty/text/binary），multipart 单独一类：
// 文件和字段只给摘要，绝不回显文件内容。
type SentBody struct {
	Kind      string         `json:"kind"`
	Size      int64          `json:"size"`
	Text      string         `json:"text,omitempty"`
	Truncated bool           `json:"truncated,omitempty"`
	Multipart *SentMultipart `json:"multipart,omitempty"`
}

// SentMultipart 是 multipart 请求体的摘要：字段只给数量，文件给名字和大小。
type SentMultipart struct {
	Fields []values.KeyValue   `json:"fields"`
	Files  []SentMultipartFile `json:"files"`
}

type SentMultipartFile struct {
	Name        string `json:"name"`
	FileName    string `json:"fileName"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
}

type SendResult struct {
	Status      int               `json:"status"`
	StatusText  string            `json:"statusText"`
	HTTPVersion string            `json:"httpVersion"`
	URL         string            `json:"url"`
	Request     *SentRequest      `json:"request,omitempty"`
	Headers     []values.KeyValue `json:"headers"`
	BodyKind    string            `json:"bodyKind"`
	BodyText    string            `json:"bodyText,omitempty"`
	BodyBase64  string            `json:"bodyBase64,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	// ContentEncoding 是响应里剩余的 Content-Encoding。
	//
	// 非空说明传输层没有（或没有能力）透明解压，响应体仍是压缩字节；前端据此
	// 提示"这是原始压缩数据"，避免用户把乱码当成服务端返回的正文。
	ContentEncoding string     `json:"contentEncoding,omitempty"`
	SizeBytes       int64      `json:"sizeBytes"`
	Truncated       bool       `json:"truncated"`
	ElapsedMs       int64      `json:"elapsedMs"`
	Redirects       []Redirect `json:"redirects"`
	ReceivedAt      string     `json:"receivedAt"`
}

// BuildVersion 由 main 注入，避免此包反向依赖插件身份常量。
var buildVersion = "0.0.0"

// SetVersion 由 main 在启动时调用一次。
func SetVersion(version string) { buildVersion = version }

func Version() string { return buildVersion }

// Send 发起一次 HTTP 请求。
//
// ctx 由调用方提供（rpc 层为每个 requestId 建立可取消上下文）；超时在这里再
// 叠加一层，两者任一触发都会中断请求。
func Send(ctx context.Context, params SendParams) (*SendResult, *apperr.Error) {
	return SendWithUploads(ctx, params, nil)
}

// SendWithUploads 与 Send 相同，但可以用 uploads 解析分块暂存的文件。
func SendWithUploads(ctx context.Context, params SendParams, uploads UploadResolver) (*SendResult, *apperr.Error) {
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

	body, pluginError := requestBody(params, uploads)
	if pluginError != nil {
		return nil, pluginError
	}

	timeoutMs := values.ClampInt(params.TimeoutMs, defaultHTTPTimeoutMs, 1, maxHTTPTimeoutMs)
	maxBody := values.ClampInt(params.MaxBodyBytes, defaultMaxBodyBytes, 1024, maxBodyBytesLimit)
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

	clonedTransport := newHTTPTransport(params.SkipTLSVerify)
	defer clonedTransport.CloseIdleConnections()

	client := &http.Client{
		Transport: clonedTransport,
		Timeout:   time.Duration(timeoutMs) * time.Millisecond,
	}
	redirects := make([]Redirect, 0, 2)
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if !followRedirects {
			return http.ErrUseLastResponse
		}
		if len(via) > maxRedirects {
			// 带上限值：前端提示里要能告诉用户"现在是 10 跳"，而不是只说失败。
			return fmt.Errorf("%w: stopped after %d redirects", errTooManyRedirects, maxRedirects)
		}
		if request.Response != nil {
			redirects = append(redirects, Redirect{
				Status: request.Response.StatusCode,
				URL:    request.URL.String(),
			})
		}
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	bodyReader, err := body.open()
	if err != nil {
		return nil, apperr.Internal("Cannot build the request body")
	}
	if body.length == 0 {
		// 自定义 reader 不会被 NewRequest 识别成 NoBody；长度 0 时显式换成
		// http.NoBody，避免空正文退化成 chunked 传输。
		_ = bodyReader.Close()
		bodyReader = http.NoBody
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), bodyReader)
	if err != nil {
		_ = bodyReader.Close()
		return nil, apperr.Invalid("Cannot build the request: " + err.Error())
	}
	if body.length > 0 {
		defer func() { _ = bodyReader.Close() }()
	}
	// body.open 是自定义 reader，http.NewRequest 推不出长度，必须显式设置，
	// 否则会退化成 chunked 传输（部分服务端/网关不接受上传使用 chunked）。
	request.ContentLength = body.length
	if body.length > 0 {
		request.GetBody = body.open
	}

	userAgentSet, headerFailure := applyUserHeaders(request, params.Headers)
	if headerFailure != nil {
		_ = bodyReader.Close()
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

	started := time.Now()
	// 在 client.Do 之前抓：此时头已经补全（User-Agent、真实 boundary 的
	// Content-Type、覆盖的 Host），重定向后 request 会被复制，抓晚了只会拿到第一跳。
	sent := sentRequest(request)
	sent.Body = body.sent
	response, err := client.Do(request)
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
				maxRedirects,
			)
		}
		return nil, httpTransportError(err)
	}
	defer response.Body.Close()

	// 2xx 的 CONNECT 响应表示连接已经切换成隧道：RFC 9110 §9.3.6 规定这种响应
	// 不带正文，服务端也不该发 Content-Length / Transfer-Encoding。真实代理会
	// 保持隧道打开，这里如果继续 ReadAll，就会一直等到对端关闭或超时，把一个
	// 已经成功的 CONNECT 变成 timeout 错误。
	//
	// 状态码不是 2xx 时按普通响应读：405/407 这类错误页正是用户要看的内容。
	tunnel := method == http.MethodConnect &&
		response.StatusCode >= 200 && response.StatusCode <= 299

	var data []byte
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
	elapsed := time.Since(started)

	contentType := response.Header.Get("Content-Type")
	// Content-Encoding 必须带出去：它为真时 bodyKind 一定是 binary，前端据此
	// 告诉用户"这是压缩后的原始字节"，而不是让人对着 base64 猜。
	contentEncoding := contentEncodingLabel(response.Header.Get("Content-Encoding"))
	bodyKind, bodyText := classifyBody(data, contentType, contentEncoding)
	// 协商结果只有响应说得准：HTTP/2 下 request.Proto 仍是 HTTP/1.1。
	sent.HTTPVersion = response.Proto
	result := &SendResult{
		Status:          response.StatusCode,
		StatusText:      statusText(response),
		HTTPVersion:     response.Proto,
		URL:             response.Request.URL.String(),
		Request:         sent,
		Headers:         headerEntries(response.Header),
		BodyKind:        bodyKind,
		ContentType:     contentType,
		ContentEncoding: contentEncoding,
		SizeBytes:       int64(len(data)),
		Truncated:       truncated,
		ElapsedMs:       elapsed.Milliseconds(),
		Redirects:       redirects,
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

func validHTTPMethod(method string) bool {
	if method == "" || len(method) > 32 {
		return false
	}
	for _, character := range method {
		if character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || character == '-' {
			continue
		}
		return false
	}
	return true
}

func parseTargetURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, errors.New("URL is not valid")
	}
	if !parsed.IsAbs() {
		return nil, errors.New("URL must be absolute and start with http:// or https://")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("Only http:// and https:// URLs are supported")
	}
	if parsed.Host == "" {
		return nil, errors.New("URL must include a host")
	}
	return parsed, nil
}

// requestBody 生成请求正文；multipart 的 Content-Type 在 bodyPlan 里携带。
func requestBody(params SendParams, uploads UploadResolver) (*bodyPlan, *apperr.Error) {
	encoding := strings.ToLower(strings.TrimSpace(params.BodyEncoding))
	if encoding == "multipart" {
		if params.Multipart == nil {
			return nil, apperr.Invalid("Multipart body is missing")
		}
		return buildMultipartBody(params.Multipart, uploads)
	}
	if params.Multipart != nil {
		return nil, apperr.Invalid("Multipart body is only valid with the multipart body encoding")
	}

	var body []byte
	switch encoding {
	case "":
		// 空字符串是旧调用（只填 bodyText、没有 bodyEncoding）的写法：按文本发送，
		// 保持兼容，不要把它也当成 none。
		body = []byte(params.BodyText)
	case "none":
		// 用户明确选了"无正文"：界面上可能还留着上次输入的 bodyText，旧实现会把
		// 它偷偷发出去，与选择矛盾。这里强制空正文，sent 摘要也随之变成 empty。
		body = nil
	case "text", "utf8", "utf-8":
		body = []byte(params.BodyText)
	case "base64":
		if params.BodyBase64 != "" {
			decoded, err := base64.StdEncoding.DecodeString(params.BodyBase64)
			if err != nil {
				return nil, apperr.Invalid("Request body is not valid base64")
			}
			body = decoded
		}
	default:
		return nil, apperr.Invalid("Unsupported body encoding")
	}
	if len(body) > maxRequestBodyBytes {
		return nil, apperr.Invalid(fmt.Sprintf("Request body is larger than %d bytes", maxRequestBodyBytes))
	}
	sent := &SentBody{Size: int64(len(body))}
	switch {
	case len(body) == 0:
		sent.Kind = "empty"
	case encoding == "base64":
		// 用户显式选了 base64，正文当二进制处理，界面给大小就够。
		sent.Kind = "binary"
	default:
		sent.Kind = "text"
		sent.Text, sent.Truncated = echoBodyText(body)
	}
	return &bodyPlan{
		length: int64(len(body)),
		sent:   sent,
		open: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		},
	}, nil
}

// echoBodyText 截出可安全展示的正文前缀。
//
// 按 rune 边界回退，避免把一个多字节字符截成半个导致 JSON 里出现乱码。
func echoBodyText(body []byte) (string, bool) {
	if len(body) <= maxEchoBodyBytes {
		return string(body), false
	}
	cut := maxEchoBodyBytes
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	return string(body[:cut]), true
}

// maxEchoFieldValueBytes 是单个 multipart 字段回显的上限。
//
// 字段值通常很短，但用户可能把整段 JSON 塞进字段里；逐字段截断比整段砍掉
// 更有用，至少还能看到字段名和前一小段内容。
const maxEchoFieldValueBytes = 1024

func echoFieldValue(value string) string {
	if len(value) <= maxEchoFieldValueBytes {
		return value
	}
	cut := maxEchoFieldValueBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "…"
}

// multipart 的规模限制。文件内容走暂存文件、流式发送，所以这里可以比内联
// base64 宽松得多；上限与前端 model.js 的 MULTIPART_* 常量保持一致。
const (
	maxMultipartFiles            = 100
	maxMultipartFileBytes  int64 = 1 << 30
	maxMultipartTotalBytes int64 = 5 << 30
)

// multipartQuoteEscaper 与 mime/multipart 内部的转义规则一致：
// 头参数里的反斜杠和双引号必须转义，否则文件名会截断 Content-Disposition。
var multipartQuoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, `\"`)

func multipartPartName(value string) (string, *apperr.Error) {
	name := strings.TrimSpace(value)
	if name == "" {
		// 前端在字段名留空时会退回默认名；这里再兜一次，避免旧调用直接失败。
		name = "file"
	}
	if strings.ContainsAny(name, "\r\n") {
		return "", apperr.Invalid("Multipart part name contains an invalid character")
	}
	return name, nil
}

// multipartPart 是一个已校验的部件。staged 部件只记录 uploadId 与大小，
// 正文在 open() 时才从暂存文件读出，避免把整个上传读进内存。
type multipartPart struct {
	disposition string
	contentType string
	data        []byte
	uploadID    string
	size        int64
}

// buildMultipartBody 组装 multipart 正文的元数据，并返回可按需重建的 bodyPlan。
//
// 长度自己算（而不是用 multipart.Writer + io.Pipe）：长度已知才能设置
// Content-Length，避免上传请求退化成 chunked；GetBody 复用同一个 open，
// 307/308 重定向时能重新打开暂存文件重发。
func buildMultipartBody(multipartBody *MultipartBody, uploads UploadResolver) (*bodyPlan, *apperr.Error) {
	if len(multipartBody.Files) > maxMultipartFiles {
		return nil, apperr.Invalid(fmt.Sprintf("A multipart request supports at most %d files", maxMultipartFiles))
	}

	boundary := multipart.NewWriter(io.Discard).Boundary()
	parts := make([]multipartPart, 0, len(multipartBody.Fields)+len(multipartBody.Files))
	total := int64(0)
	summary := &SentMultipart{
		Fields: make([]values.KeyValue, 0, len(multipartBody.Fields)),
		Files:  make([]SentMultipartFile, 0, len(multipartBody.Files)),
	}

	for _, field := range multipartBody.Fields {
		name, nameError := multipartPartName(field.Name)
		if nameError != nil {
			return nil, nameError
		}
		disposition := fmt.Sprintf(`name="%s"`, multipartQuoteEscaper.Replace(name))
		data := []byte(field.Value)
		parts = append(parts, multipartPart{disposition: disposition, data: data})
		total += int64(len(multipartPartHeader(boundary, disposition, "")) + len(data) + 2)
		summary.Fields = append(summary.Fields, values.KeyValue{Name: name, Value: echoFieldValue(field.Value)})
	}

	for _, file := range multipartBody.Files {
		name, nameError := multipartPartName(file.Name)
		if nameError != nil {
			return nil, nameError
		}
		fileName := strings.TrimSpace(file.FileName)
		if fileName == "" {
			fileName = "file"
		}
		if strings.ContainsAny(fileName, "\r\n") {
			return nil, apperr.Invalid("Multipart file name contains an invalid character")
		}
		contentType := strings.TrimSpace(file.ContentType)
		if contentType == "" || !validHeaderValue(contentType) {
			contentType = "application/octet-stream"
		}
		disposition := fmt.Sprintf(
			`name="%s"; filename="%s"`,
			multipartQuoteEscaper.Replace(name),
			multipartQuoteEscaper.Replace(fileName),
		)

		part := multipartPart{disposition: disposition, contentType: contentType}
		uploadID := strings.TrimSpace(file.UploadID)
		switch {
		case uploadID != "":
			if uploads == nil {
				return nil, apperr.Invalid("Uploaded files are not available")
			}
			size, sizeError := uploads.Stat(uploadID)
			if sizeError != nil {
				return nil, sizeError
			}
			part.uploadID = uploadID
			part.size = size
		case file.Base64 != "":
			data, decodeError := base64.StdEncoding.DecodeString(file.Base64)
			if decodeError != nil {
				return nil, apperr.Invalid(fmt.Sprintf("File %q is not valid base64", fileName))
			}
			part.data = data
			part.size = int64(len(data))
		default:
			return nil, apperr.Invalid(fmt.Sprintf("File %q has no content; choose it again", fileName))
		}
		if part.size > maxMultipartFileBytes {
			return nil, apperr.Invalid(fmt.Sprintf("File %q is larger than %d bytes", fileName, maxMultipartFileBytes))
		}
		parts = append(parts, part)
		total += int64(len(multipartPartHeader(boundary, disposition, contentType))) + part.size + 2
		summary.Files = append(summary.Files, SentMultipartFile{
			Name:        name,
			FileName:    fileName,
			ContentType: contentType,
			Size:        part.size,
		})
	}

	closing := []byte("--" + boundary + "--\r\n")
	total += int64(len(closing))
	if total > maxMultipartTotalBytes {
		return nil, apperr.Invalid(fmt.Sprintf("Request body is larger than %d bytes", maxMultipartTotalBytes))
	}

	plan := &bodyPlan{
		contentType: "multipart/form-data; boundary=" + boundary,
		length:      total,
		// 只给字段/文件摘要：文件内容可能几百 MB，界面上只需要"发了哪些东西"。
		sent: &SentBody{Kind: "multipart", Size: total, Multipart: summary},
	}
	plan.open = func() (io.ReadCloser, error) {
		readers := make([]io.Reader, 0, len(parts)*3+1)
		closers := make([]io.Closer, 0, len(parts))
		closeAll := func() {
			for _, closer := range closers {
				_ = closer.Close()
			}
		}
		for _, part := range parts {
			readers = append(readers, bytes.NewReader(multipartPartHeader(boundary, part.disposition, part.contentType)))
			if part.uploadID != "" {
				if uploads == nil {
					closeAll()
					return nil, apperr.Invalid("Uploaded files are not available")
				}
				file, openError := uploads.Open(part.uploadID)
				if openError != nil {
					closeAll()
					return nil, openError
				}
				closers = append(closers, file)
				readers = append(readers, file)
			} else {
				readers = append(readers, bytes.NewReader(part.data))
			}
			readers = append(readers, strings.NewReader("\r\n"))
		}
		readers = append(readers, bytes.NewReader(closing))
		return &multiReadCloser{Reader: io.MultiReader(readers...), closers: closers}, nil
	}
	return plan, nil
}

// multipartPartHeader 生成与 mime/multipart 兼容的部件头（含前导 boundary 与空行）。
func multipartPartHeader(boundary, disposition, contentType string) []byte {
	var header strings.Builder
	header.WriteString("--")
	header.WriteString(boundary)
	header.WriteString("\r\nContent-Disposition: form-data; ")
	header.WriteString(disposition)
	header.WriteString("\r\n")
	if contentType != "" {
		header.WriteString("Content-Type: ")
		header.WriteString(contentType)
		header.WriteString("\r\n")
	}
	header.WriteString("\r\n")
	return []byte(header.String())
}

func statusText(response *http.Response) string {
	if response.Status != "" {
		if _, text, ok := strings.Cut(response.Status, " "); ok && text != "" {
			return text
		}
	}
	if text := http.StatusText(response.StatusCode); text != "" {
		return text
	}
	return response.Status
}

// validHeaderFieldName 按 RFC 7230 的 token 规则校验头名。
//
// 不能用 textproto.CanonicalMIMEHeaderKey(name) == "" 判非法：该函数遇到非法
// 字节时返回原串而不是空串，"Bad Header"、"X:Y" 这类名字会一路漏到 client.Do，
// 最后报 "net/http: invalid header field name" 并被误分类成 network。
func validHeaderFieldName(name string) bool {
	if name == "" {
		return false
	}
	for index := 0; index < len(name); index++ {
		character := name[index]
		switch {
		case character >= 'a' && character <= 'z',
			character >= 'A' && character <= 'Z',
			character >= '0' && character <= '9':
			continue
		}
		switch character {
		// tchar 里的符号部分，见 RFC 7230 §3.2.6。
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		}
		return false
	}
	return true
}

// isWireManagedHeader 报告某个头是否由 net/http 按真实报文自行写入。
//
// Content-Length 由 request.ContentLength 决定，Transfer-Encoding 由传输层决定：
// 用户手填的值不会上线，收进 request.Header 只会让"实际请求"面板展示假值。
func isWireManagedHeader(name string) bool {
	return strings.EqualFold(name, "Content-Length") || strings.EqualFold(name, "Transfer-Encoding")
}

// applyUserHeaders 把用户填的请求头写到 request 上，并返回用户是否自带 User-Agent。
//
// 校验必须在参数边界做完：非法的头名/头值一旦留给 client.Do，只会得到传输层
// 错误，既丢了准确的 kind，也没法告诉用户是哪一行填错了。空名字以前被静默
// 跳过，但"有值没名字"的行大概率是误输入，静默丢弃同样会让用户以为发出去了。
func applyUserHeaders(request *http.Request, headers []values.KeyValue) (bool, *apperr.Error) {
	userAgentSet := false
	for _, header := range headers {
		name := strings.TrimSpace(header.Name)
		if name == "" {
			return false, apperr.Invalid("Header name is required")
		}
		if !validHeaderFieldName(name) {
			return false, apperr.Invalid(fmt.Sprintf("Invalid header name %q", name))
		}
		if !validHeaderValue(header.Value) {
			return false, apperr.Invalid(fmt.Sprintf("Header %q contains an invalid value", name))
		}
		// Host 是唯一一个"用户可覆盖、但不在 request.Header 里"的头。
		if strings.EqualFold(name, "Host") {
			request.Host = header.Value
			continue
		}
		if isWireManagedHeader(name) {
			continue
		}
		if strings.EqualFold(name, "User-Agent") {
			userAgentSet = true
		}
		request.Header.Add(name, header.Value)
	}
	return userAgentSet, nil
}

func validHeaderValue(value string) bool {
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character == '\t' {
			continue
		}
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func headerEntries(header http.Header) []values.KeyValue {
	names := make([]string, 0, len(header))
	for name := range header {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]values.KeyValue, 0, len(names))
	for _, name := range names {
		for _, value := range header.Values(name) {
			entries = append(entries, values.KeyValue{Name: name, Value: value})
		}
	}
	return entries
}

// sentRequest 把待发出的请求整理成界面可展示的条目。
//
// Host 和 Content-Length 不在 request.Header 里（分别放在 request.Host 和
// request.ContentLength），但在线上报文里一定有，所以显式补成条目——顺序也按
// 报文习惯把 Host 放第一行，其余按名字排序。
//
// Content-Length / Transfer-Encoding 在写入 request.Header 前已被丢弃，这里再
// 过滤一次：它们是按 wire 真实值补出来的，任何来自用户的同名项都必须消失，
// 否则面板会显示一个从未发出去的 999 或 chunked。
func sentRequest(request *http.Request) *SentRequest {
	host := request.Host
	if host == "" {
		host = request.URL.Host
	}
	source := headerEntries(request.Header)
	entries := make([]values.KeyValue, 0, len(source)+1)
	for _, entry := range source {
		if isWireManagedHeader(entry.Name) {
			continue
		}
		entries = append(entries, entry)
	}
	if request.ContentLength > 0 {
		entries = append(entries, values.KeyValue{
			Name:  "Content-Length",
			Value: strconv.FormatInt(request.ContentLength, 10),
		})
	}
	return &SentRequest{
		Method:        request.Method,
		URL:           request.URL.String(),
		Headers:       append([]values.KeyValue{{Name: "Host", Value: host}}, entries...),
		ContentLength: request.ContentLength,
	}
}

// textualContentType 判断 Content-Type 是否属于"应当按文本处理"的家族。
//
// 它只决定"值不值得按 charset 解码"，不决定最终 kind：真正的 backstop 是
// looksLikeUTF8Text。
func textualContentType(contentType string) bool {
	lower := strings.ToLower(contentType)
	return strings.HasPrefix(lower, "text/") ||
		strings.Contains(lower, "json") ||
		strings.Contains(lower, "xml") ||
		strings.Contains(lower, "javascript") ||
		strings.Contains(lower, "x-www-form-urlencoded") ||
		strings.Contains(lower, "graphql") ||
		strings.Contains(lower, "yaml") ||
		strings.Contains(lower, "csv")
}

// looksLikeUTF8Text 是"没有可靠编码信息时能否当文本"的唯一兜底规则。
//
// NUL 是二进制数据的强信号：U+0000 虽然是一段合法 UTF-8，但正文里几乎不会
// 出现，一旦出现就说明这更可能是压缩/序列化后的字节。
func looksLikeUTF8Text(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsRune(data, 0)
}

// utf8BOM 是 UTF-8 的字节序标记（U+FEFF 的编码）。
//
// x/net/html/charset 判定 BOM 后仍可能原样透传（UTF-8 BOM 走的是 Nop 解码器），
// 所以解码之后要自己摘掉，否则界面正文会以一个不可见字符开头。
var utf8BOM = []byte{0xef, 0xbb, 0xbf}

// declaredCharset 取出 Content-Type 里声明的 charset，并解析成可用编码。
//
// 只认 html/charset 能解析的标准标签：写了不认识的 charset 时不能硬解，
// 否则等于拿错误编码去猜。
func declaredCharset(contentType string) (encoding.Encoding, bool) {
	if strings.TrimSpace(contentType) == "" {
		return nil, false
	}
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, false
	}
	label := strings.TrimSpace(params["charset"])
	if label == "" {
		return nil, false
	}
	enc, _ := charset.Lookup(label)
	return enc, enc != nil
}

// decodeWithEncoding 用给定编码把字节转成 UTF-8。
//
// 失败有两种：解码器报错（字节不符合该编码），或解出来的东西仍不是合法
// UTF-8/含 NUL。两种都按二进制处理——返回半个字符或乱码比 base64 更难用。
func decodeWithEncoding(data []byte, enc encoding.Encoding) (string, bool) {
	decoded, _, err := transform.Bytes(enc.NewDecoder(), data)
	if err != nil {
		return "", false
	}
	decoded = bytes.TrimPrefix(decoded, utf8BOM)
	if !looksLikeUTF8Text(decoded) {
		return "", false
	}
	return string(decoded), true
}

// decodeTextBody 尝试把响应体转成 UTF-8，第二个返回值表示能否按文本展示。
//
// 编码来源的优先级：Content-Type 声明的 charset → UTF-8 自证（合法且无 NUL）
// → 正文自带线索（BOM / HTML meta charset）。都不成立时宁可退回二进制：
// charset.DetermineEncoding 的兜底是 windows-1252，它几乎能把任意字节"解码
// 成功"，用它硬解只会把真正的二进制或未知编码变成看似正常的乱码。
func decodeTextBody(data []byte, contentType string) (string, bool) {
	if enc, ok := declaredCharset(contentType); ok {
		return decodeWithEncoding(data, enc)
	}
	if looksLikeUTF8Text(data) {
		return string(bytes.TrimPrefix(data, utf8BOM)), true
	}
	enc, name, certain := charset.DetermineEncoding(data, contentType)
	// windows-1252 是"什么都没找到"时的兜底；prescan 找到 <meta charset> 时
	// certain 也是 false，但 name 会指向具体编码，那种结果可以信。
	if !certain && (name == "" || name == "windows-1252") {
		return "", false
	}
	return decodeWithEncoding(data, enc)
}

// contentEncodingLabel 规整 Content-Encoding 头。
//
// identity 等于没压缩，按空值处理；其余保留规范化后的标签，供前端展示"这段
// 正文仍是压缩字节"。
func contentEncodingLabel(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, ",")
	effective := make([]string, 0, len(parts))
	for _, part := range parts {
		label := strings.ToLower(strings.TrimSpace(part))
		if label == "" || label == "identity" {
			continue
		}
		effective = append(effective, label)
	}
	return strings.Join(effective, ", ")
}

// classifyBody 判断响应体该按文本还是二进制呈现，文本时一并给出 UTF-8 正文。
//
// contentEncoding 非空说明传输层没有透明解压：Go 只在自己加了 Accept-Encoding
// 时才自动解 gzip 并删掉这个头，所以这里还留着 Content-Encoding（deflate、br，
// 或用户手填 Accept-Encoding 导致的 gzip）就意味着 data 仍是压缩字节。自己解压
// 容易和编码协商错位，直接交给前端并保留原始字节更安全。
func classifyBody(data []byte, contentType, contentEncoding string) (string, string) {
	if len(data) == 0 {
		return "empty", ""
	}
	if contentEncoding != "" {
		return "binary", ""
	}
	if !textualContentType(contentType) {
		// 没有文本类型线索时只看字节：合法 UTF-8 且无 NUL 才当文本。
		if looksLikeUTF8Text(data) {
			return "text", string(bytes.TrimPrefix(data, utf8BOM))
		}
		return "binary", ""
	}
	if text, ok := decodeTextBody(data, contentType); ok {
		return "text", text
	}
	return "binary", ""
}

// contextFailure 优先返回"用户主动终止"或"超时"的明确分类。
//
// 网络层返回的 err 在取消场景下只是 context.Canceled，无法区分是谁取消的；
// context.Cause 能看到我们写入的 apperr.ErrCanceled 哨兵。
func contextFailure(ctx context.Context) *apperr.Error {
	if errors.Is(context.Cause(ctx), apperr.ErrCanceled) {
		return apperr.Canceled()
	}
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return apperr.Upstream(apperr.KindTimeout, "Request timed out")
	}
	return nil
}

func httpTransportError(err error) *apperr.Error {
	kind := "network"
	message := err.Error()

	var urlError *url.Error
	if errors.As(err, &urlError) && urlError.Err != nil {
		err = urlError.Err
		message = err.Error()
	}

	if errors.Is(err, context.Canceled) {
		kind = "canceled"
		message = "Request canceled"
	} else if errors.Is(err, context.DeadlineExceeded) {
		kind = "timeout"
		message = "Request timed out"
	}
	var netError net.Error
	if errors.As(err, &netError) && netError.Timeout() {
		kind = "timeout"
		message = "Request timed out"
	}
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) {
		kind = "dns"
		message = "Cannot resolve host " + dnsError.Name
	}
	var operationError *net.OpError
	if errors.As(err, &operationError) {
		if kind == "network" {
			kind = "connection"
		}
	}
	if strings.Contains(strings.ToLower(message), "x509") ||
		strings.Contains(strings.ToLower(message), "certificate") ||
		strings.Contains(strings.ToLower(message), "tls") {
		kind = "tls"
	}
	if strings.TrimSpace(message) == "" {
		message = "Request failed"
	}
	return apperr.Upstream(apperr.Kind(kind), "%s", message)
}
