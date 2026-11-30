// Package values 提供各包共用的参数结构与小工具。
//
// 这里的类型是 UI ↔ sidecar 的线上契约：字段名对应 JSON-RPC 的 params/result 形状，
// 改动会影响前端，必须与 src/lib/store.js 里的调用参数保持同步。
package values

// KeyValue 是通用键值行（请求头、查询参数、gRPC metadata）。
type KeyValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ClampInt 把数值限制在 [minimum, maximum] 内；value<=0 时取 fallback。
//
// 这类"非法输入不报错、直接夹紧"的策略只用于可容忍的数值参数（超时、上限），
// 结构性错误（缺 URL、方法名非法）一律走 apperr.Invalid 明确拒绝。
func ClampInt(value, fallback, minimum, maximum int) int {
	if value <= 0 {
		value = fallback
	}
	if value < minimum {
		return minimum
	}
	if value > maximum {
		return maximum
	}
	return value
}

// HTTPRequest 是一次 HTTP 请求的可持久化快照（与 src/lib/model.js 的 toSnapshot 对齐）。
//
// 只包含导入导出用得到的字段：文件暂存 id、超时、TLS 选项等运行期偏好不属于
// 集合文件能表达的内容。
type HTTPRequest struct {
	Method   string     `json:"method"`
	URL      string     `json:"url"`
	Params   []KeyValue `json:"params,omitempty"`
	Headers  []KeyValue `json:"headers,omitempty"`
	BodyType string     `json:"bodyType"`
	BodyText string     `json:"bodyText"`
	FormRows []FormRow  `json:"formRows,omitempty"`
}

// FormRow 是表单正文的一行；导入导出只处理文本行，文件行无法写进集合文件。
type FormRow struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

// GRPCRequest 是 gRPC 请求快照里能被集合文件表达的部分（导出时会跳过）。
type GRPCRequest struct {
	Target     string     `json:"target,omitempty"`
	Service    string     `json:"service,omitempty"`
	Method     string     `json:"method,omitempty"`
	Metadata   []KeyValue `json:"metadata,omitempty"`
	Messages   []string   `json:"messages,omitempty"`
	TLS        bool       `json:"tls,omitempty"`
	SchemaMode string     `json:"schemaMode,omitempty"`
}

// ImportVariable 是导入计划里的一个变量行。
//
// 用 Disabled 而不是 Enabled：JSON 的零值是 false，写成 Enabled 时必须依赖
// `omitempty` 的缺失语义，前端一读就会把"没写"当成"停用"。这里让缺省值表示启用。
type ImportVariable struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Disabled bool   `json:"disabled,omitempty"`
	Secret   bool   `json:"secret,omitempty"`
}

// CollectionNotice 是导入 / 导出过程中的一条警告或跳过原因。
//
// Code 是稳定的机器可读分类，前端据此选择文案；Path / Detail 只放定位信息与名字，
// 不把整段文件内容塞进来——预览结果要装进一次 JSON-RPC 响应。
type CollectionNotice struct {
	Code   string `json:"code"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// PlannedRequest 是导入计划里的一条请求，字段与前端快照一致。
type PlannedRequest struct {
	Name     string       `json:"name"`
	Folder   string       `json:"folder,omitempty"`
	Protocol string       `json:"protocol"`
	HTTP     *HTTPRequest `json:"http,omitempty"`
	GRPC     *GRPCRequest `json:"grpc,omitempty"`
}

// ImportPlan 是 collection/parse 的产物：UI 只做预览与提交。
type ImportPlan struct {
	Format    string             `json:"format"`
	Title     string             `json:"title"`
	BaseURL   string             `json:"baseUrl,omitempty"`
	Folders   []string           `json:"folders,omitempty"`
	Requests  []PlannedRequest   `json:"requests"`
	Variables []ImportVariable   `json:"variables,omitempty"`
	Warnings  []CollectionNotice `json:"warnings,omitempty"`
	Skipped   []CollectionNotice `json:"skipped,omitempty"`
}

// ExportItem 是导出时的一条已保存请求。
type ExportItem struct {
	Name     string       `json:"name"`
	Folder   string       `json:"folder,omitempty"`
	Protocol string       `json:"protocol"`
	HTTP     *HTTPRequest `json:"http,omitempty"`
	GRPC     *GRPCRequest `json:"grpc,omitempty"`
}

// ExportVariable 是随 Postman 集合一起导出的变量（secret 由前端先过滤）。
type ExportVariable struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Secret bool   `json:"secret,omitempty"`
}

// ExportParams 是 collection/build 的参数。
type ExportParams struct {
	Target string `json:"target"`
	Title  string `json:"title"`
	// Syntax 决定 OpenAPI / Swagger 的落盘语法（json 或 yaml）；Postman 只支持 json。
	Syntax    string           `json:"syntax,omitempty"`
	Items     []ExportItem     `json:"items"`
	Variables []ExportVariable `json:"variables,omitempty"`
}

// ExportResult 是 collection/build 的产物，由前端落盘或复制。
type ExportResult struct {
	Target   string             `json:"target"`
	FileName string             `json:"fileName"`
	Content  string             `json:"content"`
	Exported int                `json:"exported"`
	Skipped  []CollectionNotice `json:"skipped,omitempty"`
	Warnings []CollectionNotice `json:"warnings,omitempty"`
	// SecretsOmitted 是随文档跳过的 secret 变量条数：secret 永远不落进导出物，
	// 但用户需要知道"集合里少了几个变量"，不能让他们自己数。
	SecretsOmitted int `json:"secretsOmitted,omitempty"`
}
