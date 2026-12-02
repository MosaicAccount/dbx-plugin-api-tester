package ssetool

// 会话结束原因。前端按这些字符串选文案，sidecar 不返回用户可见的英文句子。
const (
	ReasonEOF       = "eof"        // 服务端关闭连接
	ReasonClosed    = "closed"     // 用户主动终止
	ReasonIdle      = "idle"       // 长时间没有任何事件（含心跳）
	ReasonExpired   = "expired"    // 达到会话最长时长
	ReasonReadError = "read_error" // 读失败 / 连接中断
)

// AdoptParams 是接管一条已建立事件流时的会话参数。
//
// 事件流现在由 http/send 自动识别：响应头确认是 text/event-stream 后，
// 会话直接接管这条流，不再有单独的"打开 SSE"请求。
type AdoptParams struct {
	// IdleTimeoutMs 与 MaxDurationMs 为 0 时用默认值；界面 v1 不暴露这两个开关。
	IdleTimeoutMs int `json:"idleTimeoutMs"`
	MaxDurationMs int `json:"maxDurationMs"`
	// RequestID 是发起这条流的 http/send 请求 ID。
	//
	// 会话接管请求生命周期后，request/cancel 仍要能按同一个 ID 找到它：否则
	// 取消只会 cancel 掉 streamCtx，读循环以 read_error 收尾，用户看到的是
	// "读取失败"而不是"已取消"。
	RequestID string `json:"requestId"`
}

type AdoptResult struct {
	StreamID string `json:"streamId"`
}

// Event 是投递给界面的一个事件。
type Event struct {
	Seq  int    `json:"seq"`
	Type string `json:"event"` // 缺省为 message
	ID   string `json:"id,omitempty"`
	Data string `json:"data"`
	// Retry 是服务端建议的重连间隔；-1 表示该事件没带这个字段。
	Retry     int   `json:"retry"`
	Bytes     int   `json:"bytes"`
	Truncated bool  `json:"truncated,omitempty"`
	At        int64 `json:"at"` // 相对会话开始的毫秒
}

type WaitParams struct {
	StreamID string `json:"streamId"`
	WaitMs   int    `json:"waitMs"`
}

// WaitResult 是一次 wait 的增量结果。
type WaitResult struct {
	Events   []Event `json:"events"`
	InSeq    int     `json:"inSeq"`
	Ended    bool    `json:"ended"`
	TimedOut bool    `json:"timedOut"`
	// Dropped 是因推送过快被队列丢掉的事件数；界面必须显示，不能静默。
	Dropped int `json:"dropped"`
	// 以下字段只在 Ended 为 true 时有意义。
	Reason  string `json:"reason,omitempty"`
	Kind    string `json:"kind,omitempty"`    // 仅 read_error：timeout/tls/dns/connection…
	Message string `json:"message,omitempty"` // 仅 read_error：技术细节，前端作为副文本
	LimitMs int64  `json:"limitMs,omitempty"` // 仅 idle/expired：实际时限，文案据此生成
}

type CloseParams struct {
	StreamID string `json:"streamId"`
}
