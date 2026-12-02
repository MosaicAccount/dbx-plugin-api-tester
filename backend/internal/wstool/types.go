// Package wstool 实现 WebSocket 客户端会话。
//
// 与 httptool / grpctool 的分工一致：这里只做"连接 + 收发 + 关闭"，RPC 分发与
// 参数解码在 internal/rpc。一次 ws/open 建立会话，之后 ws/send 发、ws/wait 收、
// ws/close 终止，会话表随 rpc.Handler 存活。
//
// 为什么不复用 httptool.OpenStream：WebSocket 不是"HTTP 响应的一种消费方式"，
// 而是一次 Upgrade 握手，连接本身就是会话——没有 method/body，失败形态、关闭
// 语义、双向性都和 HTTP 不同（见 docs/WebSocket 支持设计.md 第二节）。
package wstool

import (
	"time"

	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// 会话结束原因。前端按这些字符串选择文案，改动必须同步 src/lib/stream.js。
const (
	// ReasonClosed：用户主动终止（ws/close）。
	ReasonClosed = "closed"
	// ReasonPeerClosed：收到对端的关闭帧，或对端直接断开。
	ReasonPeerClosed = "peer_closed"
	// ReasonIdle：太久没有任何入站消息或心跳，janitor 回收。
	ReasonIdle = "idle"
	// ReasonExpired：达到会话最长时长。
	ReasonExpired = "expired"
	// ReasonOverflow：界面取不过来，队列暂停超时后主动断开（1013）。
	ReasonOverflow = "overflow"
	// ReasonHeartbeat：ping 写失败或长时间没有 pong，判定连接已死。
	ReasonHeartbeat = "heartbeat"
	// ReasonReadError：读 socket 出错（帧非法、连接被重置等）。
	ReasonReadError = "read_error"
)

// 消息方向。v1 只产出 in：出站消息由前端本地回显，sidecar 只回 outSeq。
const (
	DirectionIn  = "in"
	DirectionOut = "out"
)

// 消息类型。
const (
	KindText   = "text"
	KindBinary = "binary"
)

// OpenParams 是 ws/open 的参数。
//
// 字段与 src/lib/model.js 的 ws 快照一致：URL、握手头、子协议、握手超时、
// TLS 跳过校验；会话时限只在会话表里有意义，缺省时用默认值。
type OpenParams struct {
	URL           string            `json:"url"`
	Headers       []values.KeyValue `json:"headers"`
	Subprotocols  []string          `json:"subprotocols"`
	TimeoutMs     int               `json:"timeoutMs"`
	SkipTLSVerify bool              `json:"skipTlsVerify"`
	IdleTimeoutMs int               `json:"idleTimeoutMs"`
	MaxDurationMs int               `json:"maxDurationMs"`
	// RequestID 是发起这次握手的 ws/open 请求 ID。
	//
	// 连接建立后请求 context 不再约束它，request/cancel 只能靠这个 ID 反查会话；
	// 否则取消对已建立的连接完全不起作用。
	RequestID string `json:"requestId"`
}

// OpenResult 是握手成功的返回：状态、响应头、协商结果与地址回显。
//
// 前端把 headers 直接展示在「响应头」里，把 subprotocol / extensions 展示在
// 时间线的状态行上：协商结果是调试 WS 时最常被问的一件事。
type OpenResult struct {
	StreamID    string            `json:"streamId"`
	Status      int               `json:"status"`
	StatusText  string            `json:"statusText"`
	Headers     []values.KeyValue `json:"headers"`
	Subprotocol string            `json:"subprotocol"`
	Extensions  []string          `json:"extensions,omitempty"`
	URL         string            `json:"url"`
	ElapsedMs   int64             `json:"elapsedMs"`
}

// Message 是一条入站消息。
//
// 二进制只记大小与类型，不把内容放进来：大帧走一次 JSON-RPC 桥会把内存和时间
// 一起放大，而 v1 的既定边界就是"二进制只展示大小"。
type Message struct {
	Seq       int    `json:"seq"`
	Direction string `json:"dir"`
	Kind      string `json:"kind"`
	Text      string `json:"text,omitempty"`
	Bytes     int    `json:"bytes"`
	// At 是相对会话开始的毫秒数，前端不用自己换算。
	At int64 `json:"at"`
}

// CloseInfo 描述关闭握手的结果。
//
// Clean 为 false 表示 1006 这类"没有关闭帧"的异常断开：界面要据此把状态行
// 说成"连接异常断开"，而不是"对端正常关闭"。
type CloseInfo struct {
	Code   int    `json:"code"`
	Reason string `json:"reason"`
	Clean  bool   `json:"clean"`
}

// WaitResult 是 ws/wait 的返回。
//
// 字段与 ssetool.WaitResult 对齐（messages 是消息、events 是事件），
// 这样前端两个接收循环只在"消息形状"上不同，状态机可以复用。
type WaitResult struct {
	Messages []Message `json:"messages"`
	InSeq    int       `json:"inSeq"`
	OutSeq   int       `json:"outSeq"`
	Ended    bool      `json:"ended"`
	TimedOut bool      `json:"timedOut"`
	Dropped  int       `json:"dropped"`
	Reason   string    `json:"reason,omitempty"`
	Kind     string    `json:"kind,omitempty"`
	Message  string    `json:"message,omitempty"`
	// LimitMs 是 idle / expired 的实际时限，界面据此说明"为什么断"。
	LimitMs int64      `json:"limitMs,omitempty"`
	Close   *CloseInfo `json:"close,omitempty"`
}

// WaitParams 是 ws/wait 的参数。
type WaitParams struct {
	StreamID string `json:"streamId"`
	WaitMs   int    `json:"waitMs"`
}

// SendParams 是 ws/send 的参数。v1 只发送文本帧。
type SendParams struct {
	StreamID string `json:"streamId"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
}

// SendResult 返回这条出站消息的序号，供前端把本地回显与后续 wait 对齐。
type SendResult struct {
	OutSeq int `json:"outSeq"`
}

// CloseParams 是 ws/close 的参数；code / reason 缺省为 1000。
type CloseParams struct {
	StreamID string `json:"streamId"`
	Code     int    `json:"code"`
	Reason   string `json:"reason"`
}

const (
	defaultTimeoutMs = 30000
	maxTimeoutMs     = 120000

	defaultIdleTimeout = 3 * time.Minute
	minIdleTimeout     = 30 * time.Second
	maxIdleTimeout     = 15 * time.Minute

	defaultMaxDuration = 30 * time.Minute
	minMaxDuration     = time.Minute
	maxMaxDuration     = 120 * time.Minute

	maxSessions    = 2
	maxQueueEvents = 400
	maxQueueBytes  = 4 * 1024 * 1024
	maxWaitEvents  = 200
	maxWaitBytes   = 3 * 1024 * 1024

	// maxMessageBytes 是单条消息（文本或二进制）的上限。超限时由 gorilla 的
	// SetReadLimit 以 1009 结束会话：WS 没有"截断一半继续读"的语义。
	maxMessageBytes = 1024 * 1024

	// handshakeBodyPreview 是握手失败时带回界面的响应体上限。
	// 失败响应往往是 JSON 错误页，4 KB 足够看清原因，又不至于把桥撑满。
	handshakeBodyPreview = 4 * 1024

	defaultWaitMs = 20000
	minWaitMs     = 5000
	maxWaitMs     = 60000

	pingInterval = 30 * time.Second
	// pongWait 是 ping 发出去之后等 pong 的时间；超时判定连接已死。
	pongWait = 10 * time.Second
	// readIdle 是"读空闲"上限：任何消息或 pong 都会重置。
	// 必须大于 pingInterval + pongWait，否则正常的空闲连接会被误杀。
	readIdle = 75 * time.Second
	// writeTimeout 防止对端不读导致写协程永久卡死。
	writeTimeout = 10 * time.Second
	// closeGrace 是发出 close 帧后等对端 echo 的时间；超时强制断开。
	closeGrace = 3 * time.Second

	janitorInterval = 15 * time.Second
	// endedGrace 让自然结束的会话在表里多留一会儿：wait 可能还没取走最后一批
	// 消息，立刻删除会让前端收到 "not found" 而不是干净的 ended。
	endedGrace = time.Minute
)

// Timeout 返回握手超时（含默认值与上下限）。
//
// 与 httptool.SendParams.Timeout 用同一组默认值/上限：用户在同一处填的超时，
// 不该因为协议不同而被夹成两个数。它只约束连接与握手，之后由空闲/时长上限管理。
func (p OpenParams) Timeout() time.Duration {
	return time.Duration(values.ClampInt(p.TimeoutMs, defaultTimeoutMs, 1, maxTimeoutMs)) * time.Millisecond
}
