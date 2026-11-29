package collection

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// OpenAPI / Swagger 导入共用：解析 $ref、生成示例、把 operation 变成请求快照。

const (
	// maxSampleDepth 限制示例生成的递归深度；schema 成环时靠它收尾。
	maxSampleDepth = 8
	// maxSampleProps 限制一个对象示例里展开的属性数量。
	maxSampleProps = 60
	// maxSampleBytes 限制单个示例正文的大小（JSON 序列化后）。
	maxSampleBytes = 256 * 1024
)

// openAPIHTTPMethods 是 path item 下可能出现的操作键，也决定了导入顺序。
var openAPIHTTPMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// preferredMediaTypes 决定 requestBody 里多个 content type 的优先顺序。
var preferredMediaTypes = []string{
	"application/json",
	"application/x-www-form-urlencoded",
	"multipart/form-data",
	"text/plain",
	"application/xml",
	"text/xml",
	"application/yaml",
}

// refResolver 只解文档内部的 JSON Pointer（`#/...`）。
//
// 外部引用没有可移植的解析方式（可能需要网络或相对路径），一律跳过并在
// 预览里报告；循环引用用 seen 栈检测，命中后同样跳过，不让解析原地打转。
//
// ctx 用来把示例生成阶段遇到的 $ref 问题也写进预览：schema 里一个外部引用
// 如果只让字段消失、不吭声，用户看到的就是"示例 body 少了几个字段"。
type refResolver struct {
	doc map[string]any
	ctx *parseContext
}

// report 记录一条"这条引用没解开"的提示；ctx 为空时（单元测试里直接建
// resolver）静默跳过，避免为了打日志给所有调用点加参数。
func (r *refResolver) report(notice *values.CollectionNotice) {
	if notice == nil || r.ctx == nil {
		return
	}
	r.ctx.skip(notice.Code, "schema", notice.Detail)
}

func (r *refResolver) deref(node map[string]any, seen map[string]bool) (map[string]any, *values.CollectionNotice) {
	if node == nil {
		return nil, nil
	}
	ref := asString(node["$ref"])
	if ref == "" {
		return node, nil
	}
	if !strings.HasPrefix(ref, "#/") {
		return nil, &values.CollectionNotice{Code: "externalRef", Detail: ref}
	}
	if seen[ref] {
		return nil, &values.CollectionNotice{Code: "circularRef", Detail: ref}
	}
	target, ok := lookupPointer(r.doc, strings.TrimPrefix(ref, "#/"))
	if !ok {
		return nil, &values.CollectionNotice{Code: "missingRef", Detail: ref}
	}
	resolved, ok := target.(map[string]any)
	if !ok {
		return nil, &values.CollectionNotice{Code: "missingRef", Detail: ref}
	}
	seen[ref] = true
	defer delete(seen, ref)
	return r.deref(resolved, seen)
}

// lookupPointer 解析 JSON Pointer（已去掉开头的 `#/`）。
func lookupPointer(doc map[string]any, pointer string) (any, bool) {
	var current any = doc
	for _, raw := range strings.Split(pointer, "/") {
		part := strings.ReplaceAll(strings.ReplaceAll(raw, "~1", "/"), "~0", "~")
		mapping, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = mapping[part]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// ---------------------------------------------------------------------------
// 示例生成
// ---------------------------------------------------------------------------

// sample 按 schema 生成一个可发送的示例值。
//
// 优先用文档里写明的 example / default / enum；都没有时按类型给占位值。
// 这不是 schema 校验器，只求"导入后立刻能发一次"。
func (r *refResolver) sample(schema any, depth int, seen map[string]bool) any {
	if depth > maxSampleDepth {
		return nil
	}
	mapping := asMap(schema)
	if mapping == nil {
		return nil
	}
	if asString(mapping["$ref"]) != "" {
		resolved, notice := r.deref(mapping, seen)
		if notice != nil {
			// 外部引用 / 断链以前是静默跳过，用户只能看到"少字段"；现在写进预览。
			r.report(notice)
			return nil
		}
		return r.sample(resolved, depth+1, seen)
	}
	if example, ok := mapping["example"]; ok && example != nil {
		return example
	}
	if examples := asSlice(mapping["examples"]); len(examples) > 0 {
		return examples[0]
	}
	if value, ok := mapping["default"]; ok && value != nil {
		return value
	}
	if enum := asSlice(mapping["enum"]); len(enum) > 0 {
		return enum[0]
	}
	// allOf 是"所有分支都要满足"，示例必须合并各分支的属性；只取第一条会让
	// 生成的 body 缺掉后几个分支里的字段（`$ref` 组合时尤其常见）。
	if len(asSlice(mapping["allOf"])) > 0 {
		merged := r.mergeAllOf(mapping, depth, seen)
		if len(merged) > 0 {
			return r.sample(merged, depth+1, seen)
		}
		return nil
	}
	// oneOf / anyOf 是"任选其一"，取第一个能生成示例的分支即可。
	for _, key := range []string{"oneOf", "anyOf"} {
		for _, candidate := range asSlice(mapping[key]) {
			if value := r.sample(candidate, depth+1, seen); value != nil {
				return value
			}
		}
	}

	typ := asString(mapping["type"])
	if typ == "" {
		if _, ok := mapping["properties"]; ok {
			typ = "object"
		} else if _, ok := mapping["items"]; ok {
			typ = "array"
		}
	}
	switch typ {
	case "object":
		out := map[string]any{}
		properties := asMap(mapping["properties"])
		for index, name := range sortedKeys(properties) {
			if index >= maxSampleProps {
				break
			}
			out[name] = r.sample(properties[name], depth+1, seen)
		}
		return out
	case "array":
		item := r.sample(mapping["items"], depth+1, seen)
		if item == nil {
			return []any{}
		}
		return []any{item}
	case "string":
		return sampleString(asString(mapping["format"]))
	case "integer", "number":
		return 0
	case "boolean":
		return false
	}
	return nil
}

// mergeAllOf 合并 allOf 各分支的 properties，得到一份可用于生成示例的 schema。
//
// 合并规则刻意保守：只合并 properties / type / items，够生成示例即可；同名属性
// 以靠后的分支为准（后写覆盖先写，和 JSON 合并的直觉一致）。分支自己还带 allOf
// 时递归展开，深度上限沿用 maxSampleDepth。
func (r *refResolver) mergeAllOf(mapping map[string]any, depth int, seen map[string]bool) map[string]any {
	merged := map[string]any{}
	if len(asSlice(mapping["allOf"])) == 0 {
		return mapping
	}
	mergeInto := func(source map[string]any) {
		if source == nil {
			return
		}
		if typ := asString(source["type"]); typ != "" && asString(merged["type"]) == "" {
			merged["type"] = typ
		}
		if items, ok := source["items"]; ok {
			merged["items"] = items
		}
		if properties := asMap(source["properties"]); len(properties) > 0 {
			target := asMap(merged["properties"])
			if target == nil {
				target = map[string]any{}
				merged["properties"] = target
			}
			for name, property := range properties {
				target[name] = property
			}
		}
	}
	for _, branch := range asSlice(mapping["allOf"]) {
		resolved, notice := r.deref(asMap(branch), seen)
		if notice != nil {
			r.report(notice)
			continue
		}
		if len(asSlice(resolved["allOf"])) > 0 && depth < maxSampleDepth {
			mergeInto(r.mergeAllOf(resolved, depth+1, seen))
			continue
		}
		mergeInto(resolved)
	}
	// 与 allOf 并列写的 properties / type 也属于同一份 schema。
	if properties := asMap(mapping["properties"]); len(properties) > 0 {
		target := asMap(merged["properties"])
		if target == nil {
			target = map[string]any{}
			merged["properties"] = target
		}
		for name, property := range properties {
			target[name] = property
		}
	}
	if typ := asString(mapping["type"]); typ != "" {
		merged["type"] = typ
	}
	if len(asMap(merged["properties"])) > 0 && asString(merged["type"]) == "" {
		merged["type"] = "object"
	}
	return merged
}

func sampleString(format string) string {
	switch format {
	case "date-time":
		return "2024-01-01T00:00:00Z"
	case "date":
		return "2024-01-01"
	case "uuid":
		return "00000000-0000-0000-0000-000000000000"
	case "email":
		return "user@example.com"
	case "uri", "url":
		return "https://example.com"
	case "byte":
		return "c3RyaW5n"
	}
	return "string"
}

// sampleText 把示例值压成一个可直接放进 URL / 表单字段的字符串。
func sampleText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case map[string]any, []any:
		return prettyJSON(typed, "")
	}
	return fmt.Sprint(value)
}

// ---------------------------------------------------------------------------
// 参数
// ---------------------------------------------------------------------------

// apiParameter 是解析后的参数；Schema 只在 Swagger 的 body 参数上有值。
type apiParameter struct {
	Name     string
	In       string
	Example  string
	Required bool
	Type     string
	Schema   any
	// ExampleValue 是参数上写的原始示例值（`example` / `x-example`）。
	// body 参数需要的是它而不是字符串化的 Example：导出时写进去的对象 / 数组 /
	// 数字 / 布尔 / null 必须能原样再读回来。
	ExampleValue any
	HasExample   bool
}

func (r *refResolver) parameters(raw []any, ctx *parseContext, where string) []apiParameter {
	params := make([]apiParameter, 0, len(raw))
	for index, entry := range raw {
		mapping, notice := r.deref(asMap(entry), map[string]bool{})
		if notice != nil {
			ctx.skip(notice.Code, fmt.Sprintf("%s.parameters[%d]", where, index), notice.Detail)
			continue
		}
		if mapping == nil {
			continue
		}
		name := strings.TrimSpace(asString(mapping["name"]))
		in := strings.ToLower(strings.TrimSpace(asString(mapping["in"])))
		if name == "" || in == "" {
			continue
		}
		exampleValue, hasExample := mapping["example"]
		if !hasExample {
			exampleValue, hasExample = mapping["x-example"]
		}
		example := parameterExample(mapping, r)
		if in == "path" {
			// 路径参数不能按类型编一个示例值（`{id}` 会变成 `/users/string`）：
			// 没有真实示例时保留占位符，让用户打开请求后自己填。
			example = pathParameterExample(mapping)
		}
		params = append(params, apiParameter{
			Name:         name,
			In:           in,
			Example:      example,
			Required:     asBool(mapping["required"]),
			Type:         strings.ToLower(strings.TrimSpace(asString(mapping["type"]))),
			Schema:       mapping["schema"],
			ExampleValue: exampleValue,
			HasExample:   hasExample,
		})
	}
	return params
}

// pathParameterExample 只取文档里**明确写出来**的示例值。
//
// 顺序与 parameterExample 一致，但去掉了"按 schema 类型生成占位值"这一步：
// 把 `{id}` 换成 `string` 会让导出再导入的路径模板丢失，比保留占位符更糟。
func pathParameterExample(mapping map[string]any) string {
	if example, ok := mapping["example"]; ok && example != nil {
		return sampleText(example)
	}
	if examples := asMap(mapping["examples"]); len(examples) > 0 {
		first := asMap(examples[sortedKeys(examples)[0]])
		if value, ok := first["value"]; ok && value != nil {
			return sampleText(value)
		}
	}
	for _, source := range []map[string]any{mapping, asMap(mapping["schema"])} {
		if source == nil {
			continue
		}
		if example, ok := source["example"]; ok && example != nil {
			return sampleText(example)
		}
		if value, ok := source["default"]; ok && value != nil {
			return sampleText(value)
		}
		if enum := asSlice(source["enum"]); len(enum) > 0 {
			return sampleText(enum[0])
		}
	}
	return ""
}

func parameterExample(mapping map[string]any, r *refResolver) string {
	if example, ok := mapping["example"]; ok && example != nil {
		return sampleText(example)
	}
	if examples := asMap(mapping["examples"]); len(examples) > 0 {
		first := asMap(examples[sortedKeys(examples)[0]])
		if value, ok := first["value"]; ok && value != nil {
			return sampleText(value)
		}
	}
	if schema := r.sample(mapping["schema"], 0, map[string]bool{}); schema != nil {
		return sampleText(schema)
	}
	if value, ok := mapping["default"]; ok && value != nil {
		return sampleText(value)
	}
	if enum := asSlice(mapping["enum"]); len(enum) > 0 {
		return sampleText(enum[0])
	}
	return ""
}

// mergeParameters 让 operation 级参数覆盖 path 级的同名参数（按 in + name 匹配）。
func mergeParameters(base, override []apiParameter) []apiParameter {
	merged := make([]apiParameter, 0, len(base)+len(override))
	index := make(map[string]int, len(base))
	for _, param := range base {
		index[param.In+"\x00"+param.Name] = len(merged)
		merged = append(merged, param)
	}
	for _, param := range override {
		key := param.In + "\x00" + param.Name
		if at, ok := index[key]; ok {
			merged[at] = param
			continue
		}
		index[key] = len(merged)
		merged = append(merged, param)
	}
	return merged
}

// pathTemplatePattern 匹配 `{{name}}` 模板片段；替换路径参数时要原样保留。
var pathTemplatePattern = regexp.MustCompile(`\{\{[^{}]*\}\}`)

// escapePathValue 转义路径参数示例值，但保留 `{{name}}` 模板原文。
//
// 示例值里带 `/`、`?`、`#` 时，直接拼进 URL 会改变路径结构（一个 id 变成两段路径），
// 所以按路径段转义。模板片段不能转义：`{{id}}` 在发送前还要被变量环境替换。
func escapePathValue(value string) string {
	var builder strings.Builder
	last := 0
	for _, match := range pathTemplatePattern.FindAllStringIndex(value, -1) {
		builder.WriteString(url.PathEscape(value[last:match[0]]))
		builder.WriteString(value[match[0]:match[1]])
		last = match[1]
	}
	builder.WriteString(url.PathEscape(value[last:]))
	return builder.String()
}

// applyParameters 把参数落到 URL 占位符、query、请求头与 Cookie 上。
//
// 只替换有示例值的 path 参数；没有示例时保留 `{name}`，让用户打开请求后自己填，
// 而不是把占位符悄悄换成空串（那样 URL 看起来"正常"却指向错误的资源）。
func applyParameters(http *values.HTTPRequest, params []apiParameter, rawURL string) string {
	cookies := make([]string, 0, 2)
	for _, param := range params {
		switch param.In {
		case "path":
			if param.Example != "" {
				rawURL = strings.ReplaceAll(rawURL, "{"+param.Name+"}", escapePathValue(param.Example))
			}
		case "query":
			addParam(http, param.Name, param.Example)
		case "header":
			addHeader(http, param.Name, param.Example)
		case "cookie":
			cookies = append(cookies, param.Name+"="+param.Example)
		}
	}
	if len(cookies) > 0 {
		appendCookie(http, strings.Join(cookies, "; "))
	}
	return rawURL
}

func addParam(http *values.HTTPRequest, name, value string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	for _, row := range http.Params {
		if row.Name == name {
			return
		}
	}
	http.Params = append(http.Params, values.KeyValue{Name: name, Value: value})
}

func addHeader(http *values.HTTPRequest, name, value string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	for _, row := range http.Headers {
		if strings.EqualFold(row.Name, name) {
			return
		}
	}
	http.Headers = append(http.Headers, values.KeyValue{Name: name, Value: value})
}

// hasHeader 让安全方案与文档里已有的同名请求头共存，不重复添加。
func hasHeader(http *values.HTTPRequest, name string) bool {
	for _, row := range http.Headers {
		if strings.EqualFold(row.Name, name) {
			return true
		}
	}
	return false
}

func appendCookie(http *values.HTTPRequest, cookie string) {
	if strings.TrimSpace(cookie) == "" {
		return
	}
	for index, row := range http.Headers {
		if strings.EqualFold(row.Name, "Cookie") {
			if strings.TrimSpace(row.Value) == "" {
				http.Headers[index].Value = cookie
			} else {
				http.Headers[index].Value += "; " + cookie
			}
			return
		}
	}
	http.Headers = append(http.Headers, values.KeyValue{Name: "Cookie", Value: cookie})
}

// ---------------------------------------------------------------------------
// 安全方案
// ---------------------------------------------------------------------------

// authScheme 是把 OpenAPI / Swagger 的安全方案归一化后的结果。
type authScheme struct {
	Kind   string // bearer | basic | apiKey | unsupported
	Name   string // apiKey 的键名
	In     string // header | query | cookie
	Detail string
}

// applySecurity 应用一组 security requirement。
//
// security 是"可选方案"的列表：同一项里的多个方案是 AND，项与项之间是 OR。
// 导入只取第一种可表达的组合，避免同一个请求里塞进多套互相矛盾的凭据。
func applySecurity(http *values.HTTPRequest, requirements []any, schemes map[string]authScheme, ctx *parseContext, where string) {
	if len(requirements) == 0 || schemes == nil {
		return
	}
	first := asMap(requirements[0])
	if first == nil {
		return
	}
	for _, name := range sortedKeys(first) {
		scheme, ok := schemes[name]
		if !ok {
			ctx.skip("missingRef", where+".security", "#/securitySchemes/"+name)
			continue
		}
		applyAuthScheme(http, scheme, ctx)
	}
}

func applyAuthScheme(http *values.HTTPRequest, scheme authScheme, ctx *parseContext) {
	switch scheme.Kind {
	case "bearer":
		if !hasHeader(http, "Authorization") {
			http.Headers = append(http.Headers, values.KeyValue{Name: "Authorization", Value: "Bearer "})
		}
		ctx.warn("authPlaceholder", "security", "bearer")
	case "basic":
		if !hasHeader(http, "Authorization") {
			http.Headers = append(http.Headers, values.KeyValue{Name: "Authorization", Value: "Basic "})
		}
		ctx.warn("authPlaceholder", "security", "basic")
	case "apiKey":
		switch scheme.In {
		case "query":
			addParam(http, scheme.Name, "")
		case "cookie":
			appendCookie(http, scheme.Name+"=")
		default:
			addHeader(http, scheme.Name, "")
		}
		ctx.warn("authPlaceholder", "security", scheme.Name)
	case "unsupported":
		ctx.warn("unsupportedAuth", "security", scheme.Detail)
	}
}

func openAPISchemes(doc map[string]any) map[string]authScheme {
	raw := asMap(asMap(doc["components"])["securitySchemes"])
	schemes := make(map[string]authScheme, len(raw))
	for name, value := range raw {
		mapping := asMap(value)
		switch strings.ToLower(asString(mapping["type"])) {
		case "http":
			kind := strings.ToLower(asString(mapping["scheme"]))
			switch kind {
			case "bearer", "basic":
				schemes[name] = authScheme{Kind: kind}
			default:
				schemes[name] = authScheme{Kind: "unsupported", Detail: "http " + kind}
			}
		case "apikey":
			in := strings.ToLower(asString(mapping["in"]))
			if in == "" {
				in = "header"
			}
			schemes[name] = authScheme{Kind: "apiKey", Name: asString(mapping["name"]), In: in}
		case "oauth2", "openidconnect":
			schemes[name] = authScheme{Kind: "unsupported", Detail: strings.ToLower(asString(mapping["type"]))}
		default:
			schemes[name] = authScheme{Kind: "unsupported", Detail: asString(mapping["type"])}
		}
	}
	return schemes
}

func swaggerSchemes(doc map[string]any) map[string]authScheme {
	raw := asMap(doc["securityDefinitions"])
	schemes := make(map[string]authScheme, len(raw))
	for name, value := range raw {
		mapping := asMap(value)
		switch strings.ToLower(asString(mapping["type"])) {
		case "basic":
			schemes[name] = authScheme{Kind: "basic"}
		case "apikey":
			in := strings.ToLower(asString(mapping["in"]))
			if in == "" {
				in = "header"
			}
			schemes[name] = authScheme{Kind: "apiKey", Name: asString(mapping["name"]), In: in}
		default:
			schemes[name] = authScheme{Kind: "unsupported", Detail: asString(mapping["type"])}
		}
	}
	return schemes
}

// ---------------------------------------------------------------------------
// 请求体
// ---------------------------------------------------------------------------

// mediaTypeBase 归一化 media type：去掉 `; charset=...` 之类参数并转小写。
//
// OpenAPI 的 content key、Swagger 的 consumes、Postman 的 Content-Type 三处都可能是
// `application/json; charset=utf-8` 这种带参数写法，比较前必须先按 RFC 解析一次，
// 否则正文会被当成不支持的类型静默丢掉。
func mediaTypeBase(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if parsed, _, err := mime.ParseMediaType(trimmed); err == nil {
		return strings.ToLower(parsed)
	}
	// 解析失败（例如手写的 `application/json ;charset=`）时退回手工切分。
	if index := strings.IndexByte(trimmed, ';'); index >= 0 {
		trimmed = trimmed[:index]
	}
	return strings.ToLower(strings.TrimSpace(trimmed))
}

func lookupMediaType(content map[string]any, wanted string) (map[string]any, bool) {
	if media := asMap(content[wanted]); media != nil {
		return media, true
	}
	wantedBase := mediaTypeBase(wanted)
	for key, value := range content {
		if mediaTypeBase(key) != wantedBase {
			continue
		}
		if media := asMap(value); media != nil {
			return media, true
		}
	}
	return nil, false
}

func pickMediaType(content map[string]any) (string, map[string]any) {
	for _, wanted := range preferredMediaTypes {
		if media, ok := lookupMediaType(content, wanted); ok {
			return wanted, media
		}
	}
	for _, key := range sortedKeys(content) {
		if media := asMap(content[key]); media != nil {
			return key, media
		}
	}
	return "", nil
}

// jsonBody 取 media type 里的示例；没有示例时按 schema 生成。
func (r *refResolver) jsonBody(media map[string]any) string {
	if example, ok := media["example"]; ok && example != nil {
		return clampBody(prettyJSON(example, "{}"))
	}
	if examples := asMap(media["examples"]); len(examples) > 0 {
		first := asMap(examples[sortedKeys(examples)[0]])
		if value, ok := first["value"]; ok && value != nil {
			return clampBody(prettyJSON(value, "{}"))
		}
	}
	sample := r.sample(media["schema"], 0, map[string]bool{})
	if sample == nil {
		return "{}"
	}
	return clampBody(prettyJSON(sample, "{}"))
}

// textBody 取 media type 里的示例并转成纯文本。
func (r *refResolver) textBody(media map[string]any) string {
	if example, ok := media["example"]; ok && example != nil {
		return clampBody(sampleText(example))
	}
	sample := r.sample(media["schema"], 0, map[string]bool{})
	if sample == nil {
		return ""
	}
	return clampBody(sampleText(sample))
}

// xmlBody 按 schema 生成一份最小 XML 示例。
//
// 以前 XML 正文直接走 sampleText，结果是 JSON 文本却被标成 application/xml：
// bodyType 与正文格式对不上，服务端收到的不是 XML。这里按示例值递归拼元素，
// 至少是结构正确、能直接发送的 XML。
func (r *refResolver) xmlBody(media map[string]any) string {
	root := "root"
	schema, notice := r.deref(asMap(media["schema"]), map[string]bool{})
	if notice != nil {
		r.report(notice)
	}
	if name := asString(asMap(schema["xml"])["name"]); name != "" {
		root = xmlElementName(name)
	}

	var example any
	if value, ok := media["example"]; ok && value != nil {
		example = value
	} else {
		example = r.sample(media["schema"], 0, map[string]bool{})
	}
	// 示例本身就是一段 XML 文本时原样保留，不要把它再包一层并转义。
	if text, isText := example.(string); isText && strings.HasPrefix(strings.TrimSpace(text), "<") {
		return clampBody(text)
	}
	return clampBody(sampleXML(root, example))
}

// xmlElementName 把任意 schema 名字收敛成合法 XML 元素名。
func xmlElementName(value string) string {
	var builder strings.Builder
	for index, character := range value {
		letter := character == '_' || character == '-' || character == '.' ||
			character >= 'a' && character <= 'z' ||
			character >= 'A' && character <= 'Z' ||
			index > 0 && character >= '0' && character <= '9'
		if letter {
			builder.WriteRune(character)
		}
	}
	name := builder.String()
	if name == "" {
		return "root"
	}
	if first := name[0]; first >= '0' && first <= '9' {
		return "n" + name
	}
	return name
}

// xmlEscaper 只转义 XML 文本节点里必须转义的五个字符。
var xmlEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&apos;",
)

// sampleXML 把示例值（对象 / 数组 / 标量）序列化成 XML。
func sampleXML(name string, value any) string {
	switch typed := value.(type) {
	case map[string]any:
		var builder strings.Builder
		builder.WriteString("<" + name + ">")
		for _, key := range sortedKeys(typed) {
			builder.WriteString(sampleXML(xmlElementName(key), typed[key]))
		}
		builder.WriteString("</" + name + ">")
		return builder.String()
	case []any:
		var builder strings.Builder
		builder.WriteString("<" + name + ">")
		for _, item := range typed {
			builder.WriteString(sampleXML("item", item))
		}
		builder.WriteString("</" + name + ">")
		return builder.String()
	}
	return "<" + name + ">" + xmlEscaper.Replace(sampleText(value)) + "</" + name + ">"
}

// formRows 从示例或 schema 属性生成表单行；文件字段单独返回，由调用方报告。
func (r *refResolver) formRows(media map[string]any, ctx *parseContext, where string) ([]values.FormRow, bool) {
	rows := make([]values.FormRow, 0, 4)
	if example := asMap(media["example"]); len(example) > 0 {
		for _, name := range sortedKeys(example) {
			rows = append(rows, values.FormRow{Kind: "text", Name: name, Value: sampleText(example[name])})
		}
		return rows, false
	}
	schema, notice := r.deref(asMap(media["schema"]), map[string]bool{})
	if notice != nil {
		ctx.skip(notice.Code, where+".requestBody.schema", notice.Detail)
		return rows, false
	}
	properties := asMap(schema["properties"])
	hasFile := false
	for index, name := range sortedKeys(properties) {
		if index >= maxSampleProps {
			break
		}
		property := asMap(properties[name])
		format := strings.ToLower(asString(property["format"]))
		typ := strings.ToLower(asString(property["type"]))
		if format == "binary" || format == "byte" || typ == "file" {
			hasFile = true
			continue
		}
		rows = append(rows, values.FormRow{
			Kind:  "text",
			Name:  name,
			Value: sampleText(r.sample(property, 0, map[string]bool{})),
		})
	}
	return rows, hasFile
}

// clampBody 限制单个示例正文的大小，避免一个巨大 schema 撑爆预览。
// 截断后清掉半个 UTF-8 字符：JSON 编码会把无效字节替换成 U+FFFD，正文看起来
// 就会以一个莫名其妙的字符结尾。
func clampBody(value string) string {
	if len(value) <= maxSampleBytes {
		return value
	}
	return strings.ToValidUTF8(value[:maxSampleBytes], "")
}

// ---------------------------------------------------------------------------
// OpenAPI 3.x
// ---------------------------------------------------------------------------

func parseOpenAPI(doc map[string]any) (*values.ImportPlan, *apperr.Error) {
	ctx := newParseContext("openapi3", collectionTitle(doc, "OpenAPI"))
	resolver := &refResolver{doc: doc, ctx: ctx}
	rootBase := resolver.openAPIServerBase(asSlice(doc["servers"]), ctx, "servers")
	ctx.plan.BaseURL = rootBase
	reportServerBase(ctx, rootBase, "servers")
	// 我们自己的导出会把环境写成扩展字段；以前只写不读，导出再导入就丢光了变量。
	ctx.plan.Variables = importExtensionVariables(doc["x-dbx-variables"])

	paths := asMap(doc["paths"])
	if len(paths) == 0 {
		return nil, invalidNoPaths("OpenAPI")
	}
	securitySchemes := openAPISchemes(doc)
	globalSecurity := asSlice(doc["security"])

	for _, path := range sortedKeys(paths) {
		item := asMap(paths[path])
		if item == nil {
			continue
		}
		// path 级 servers 覆盖文档级（OpenAPI 3 允许）。
		pathBase := rootBase
		if servers := asSlice(item["servers"]); len(servers) > 0 {
			pathBase = resolver.openAPIServerBase(servers, ctx, path)
			reportServerBase(ctx, pathBase, path)
		}
		shared := resolver.parameters(asSlice(item["parameters"]), ctx, path)
		for _, method := range openAPIHTTPMethods {
			operation := asMap(item[method])
			if operation == nil {
				continue
			}
			// operation 级 servers 最具体，优先于 path / 文档级：多 host 的请求
			// 靠它才能在往返后仍指向各自的主机。
			requestBase := pathBase
			if servers := asSlice(operation["servers"]); len(servers) > 0 {
				requestBase = resolver.openAPIServerBase(servers, ctx, path+"."+method)
				reportServerBase(ctx, requestBase, path+"."+method)
			}
			resolver.addOpenAPIOperation(ctx, requestBase, path, method, operation, shared, globalSecurity, securitySchemes)
		}
	}
	if ctx.failure != nil {
		return nil, ctx.failure
	}
	return ctx.plan, nil
}

func invalidNoPaths(kind string) *apperr.Error {
	return apperr.Invalid("The %s document has no paths to import.", kind)
}

// openAPIServerBase 把 servers[0] 解析成基础地址。
//
// server 变量没有默认值时**不能**替换成空串：`https://{host}/v1` 会变成
// `https:///v1`，前端 `new URL()` 会把它归一化成 host=v1，请求就悄悄发到了
// 错误的主机。这里保留占位符并报告，让用户看到"缺变量"而不是"一个能发的地址"。
func (r *refResolver) openAPIServerBase(servers []any, ctx *parseContext, where string) string {
	if len(servers) == 0 {
		return ""
	}
	server := asMap(servers[0])
	base := strings.TrimSpace(asString(server["url"]))
	if base == "" {
		return ""
	}
	variables := asMap(server["variables"])
	for _, name := range sortedKeys(variables) {
		token := "{" + name + "}"
		if !strings.Contains(base, token) {
			continue
		}
		spec := asMap(variables[name])
		value := asString(spec["default"])
		if value == "" {
			if enum := asSlice(spec["enum"]); len(enum) > 0 {
				value = asStringValue(enum[0])
			}
		}
		if value == "" {
			ctx.warn("missingServerVariable", where, name)
			continue
		}
		base = strings.ReplaceAll(base, token, value)
	}
	return base
}

// reportServerBase 校验基础地址是否真的可用。
//
// 相对 base（`/api`）和空 host（`https:///v1`）都不可能发出去；以前只在 base 为
// 空串时提示，导入显示成功、发送时才报 invalid URL。
func reportServerBase(ctx *parseContext, base, where string) {
	if base == "" {
		ctx.warn("missingServer", where, "")
		return
	}
	// 含 `{{name}}` 的基址由前端变量环境展开，导入时不能按字面 URL 判断。
	if absoluteHTTPURL(base) || templateServerURL(base) {
		return
	}
	ctx.warn("missingServer", where, base)
}

// templateServerURL 判断基址是否是一段待展开的模板。
func templateServerURL(value string) bool {
	return strings.Contains(value, "{{") && strings.Contains(value, "}}")
}

// absoluteHTTPURL 判断是不是带 host 的绝对 http(s) 地址。
func absoluteHTTPURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return parsed.Host != ""
}

func (r *refResolver) addOpenAPIOperation(
	ctx *parseContext,
	base, path, method string,
	operation map[string]any,
	shared []apiParameter,
	globalSecurity []any,
	securitySchemes map[string]authScheme,
) {
	http := &values.HTTPRequest{Method: strings.ToUpper(method), BodyType: "none"}
	params := mergeParameters(shared, r.parameters(asSlice(operation["parameters"]), ctx, path+"."+method))
	http.URL = joinRequestURL(base, applyParameters(http, params, path))

	security := asSlice(operation["security"])
	if security == nil {
		security = globalSecurity
	}
	applySecurity(http, security, securitySchemes, ctx, path+"."+method)

	r.applyOpenAPIRequestBody(ctx, operation, http, path+"."+method)

	folder := ""
	if tags := asSlice(operation["tags"]); len(tags) > 0 {
		folder = ctx.addFolder(asString(tags[0]))
	}
	ctx.addRequest(values.PlannedRequest{
		Name: requestDisplayName(
			asString(operation["summary"]),
			asString(operation["operationId"]),
			method,
			path,
		),
		Folder:   folder,
		Protocol: "http",
		HTTP:     http,
	})
}

func (r *refResolver) applyOpenAPIRequestBody(ctx *parseContext, operation map[string]any, http *values.HTTPRequest, where string) {
	raw, ok := operation["requestBody"]
	if !ok || raw == nil {
		return
	}
	body, notice := r.deref(asMap(raw), map[string]bool{})
	if notice != nil {
		ctx.skip(notice.Code, where+".requestBody", notice.Detail)
		return
	}
	content := asMap(body["content"])
	if len(content) == 0 {
		return
	}
	mediaType, media := pickMediaType(content)
	base := mediaTypeBase(mediaType)
	switch {
	case isJSONMedia(base):
		http.BodyType = "json"
		http.BodyText = r.jsonBody(media)
	case base == "application/x-www-form-urlencoded":
		http.BodyType = "form"
		rows, _ := r.formRows(media, ctx, where)
		http.FormRows = rows
	case base == "multipart/form-data":
		// 文件上传无法用一次 HTTP 请求的快照表达：降级成 urlencoded 文本字段，
		// 并在预览里说明，用户需要自己改回 multipart 并挂文件。
		http.BodyType = "form"
		rows, hasFile := r.formRows(media, ctx, where)
		http.FormRows = rows
		ctx.warn("multipartDegraded", where, mediaType)
		if hasFile {
			ctx.warn("multipartFilesDropped", where, mediaType)
		}
	case strings.HasPrefix(base, "text/"):
		http.BodyType = "text"
		http.BodyText = r.textBody(media)
	case strings.HasSuffix(base, "+xml") || base == "application/xml":
		http.BodyType = "xml"
		http.BodyText = r.xmlBody(media)
	default:
		ctx.warn("unsupportedBody", where, mediaType)
	}
}

// isJSONMedia 判断 media type 是不是 JSON 系（含带参数的写法和 `+json` 后缀）。
func isJSONMedia(mediaType string) bool {
	base := mediaTypeBase(mediaType)
	return base == "application/json" || strings.HasSuffix(base, "+json")
}

// ---------------------------------------------------------------------------
// Swagger 2.0
// ---------------------------------------------------------------------------

func parseSwagger(doc map[string]any) (*values.ImportPlan, *apperr.Error) {
	ctx := newParseContext("swagger2", collectionTitle(doc, "Swagger"))
	resolver := &refResolver{doc: doc, ctx: ctx}
	base := swaggerBaseURL(doc)
	ctx.plan.BaseURL = base
	reportServerBase(ctx, base, "host")
	ctx.plan.Variables = importExtensionVariables(doc["x-dbx-variables"])
	paths := asMap(doc["paths"])
	if len(paths) == 0 {
		return nil, invalidNoPaths("Swagger")
	}
	securitySchemes := swaggerSchemes(doc)
	globalSecurity := asSlice(doc["security"])
	globalConsumes := stringList(doc["consumes"])

	for _, path := range sortedKeys(paths) {
		item := asMap(paths[path])
		if item == nil {
			continue
		}
		shared := resolver.parameters(asSlice(item["parameters"]), ctx, path)
		for _, method := range openAPIHTTPMethods {
			operation := asMap(item[method])
			if operation == nil {
				continue
			}
			resolver.addSwaggerOperation(ctx, base, path, method, operation, shared, globalSecurity, securitySchemes, globalConsumes)
		}
	}
	if ctx.failure != nil {
		return nil, ctx.failure
	}
	return ctx.plan, nil
}

func swaggerBaseURL(doc map[string]any) string {
	// 我们自己的导出会用它保存"变量形式的基础地址"（Swagger 2 的 host 表达不了）。
	if server := strings.TrimSpace(asString(doc["x-dbx-server"])); server != "" {
		return server
	}
	scheme := "https"
	if schemes := stringList(doc["schemes"]); len(schemes) > 0 {
		scheme = strings.ToLower(schemes[0])
	}
	host := strings.TrimSpace(asString(doc["host"]))
	basePath := strings.TrimSpace(asString(doc["basePath"]))
	if basePath != "" && !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	basePath = strings.TrimRight(basePath, "/")
	if host == "" {
		return basePath
	}
	return scheme + "://" + host + basePath
}

func (r *refResolver) addSwaggerOperation(
	ctx *parseContext,
	base, path, method string,
	operation map[string]any,
	shared []apiParameter,
	globalSecurity []any,
	securitySchemes map[string]authScheme,
	globalConsumes []string,
) {
	http := &values.HTTPRequest{Method: strings.ToUpper(method), BodyType: "none"}
	params := mergeParameters(shared, r.parameters(asSlice(operation["parameters"]), ctx, path+"."+method))
	http.URL = joinRequestURL(base, applyParameters(http, params, path))

	security := asSlice(operation["security"])
	if security == nil {
		security = globalSecurity
	}
	applySecurity(http, security, securitySchemes, ctx, path+"."+method)

	consumes := stringList(operation["consumes"])
	if len(consumes) == 0 {
		consumes = globalConsumes
	}
	r.applySwaggerBody(ctx, params, consumes, http, path+"."+method)

	folder := ""
	if tags := asSlice(operation["tags"]); len(tags) > 0 {
		folder = ctx.addFolder(asString(tags[0]))
	}
	ctx.addRequest(values.PlannedRequest{
		Name: requestDisplayName(
			asString(operation["summary"]),
			asString(operation["operationId"]),
			method,
			path,
		),
		Folder:   folder,
		Protocol: "http",
		HTTP:     http,
	})
}

func (r *refResolver) applySwaggerBody(ctx *parseContext, params []apiParameter, consumes []string, http *values.HTTPRequest, where string) {
	contentType := "application/json"
	if len(consumes) > 0 {
		contentType = consumes[0]
	}
	formMedia := isFormMediaType(contentType)

	// Swagger 2 既可能用 body 参数（JSON / XML），也可能用 formData 参数（表单）。
	// 两者同时出现、consumes 又是表单类型时，真正能发出去的是 formData：以前
	// 先写 bodyText 再用表单覆盖 BodyType，JSON 正文残留在快照里被当成表单发出去。
	var bodyParam *apiParameter
	formRows := make([]values.FormRow, 0, 4)
	hasForm := false
	for index := range params {
		param := params[index]
		switch param.In {
		case "body":
			bodyParam = &params[index]
		case "formdata":
			hasForm = true
			// Swagger 2.0 把类型写在参数上（type: file），不是 schema 里。
			if param.Type == "file" {
				ctx.warn("multipartFilesDropped", where, param.Name)
				continue
			}
			formRows = append(formRows, values.FormRow{Kind: "text", Name: param.Name, Value: param.Example})
		}
	}

	if hasForm && formMedia {
		if bodyParam != nil {
			ctx.warn("bodyIgnored", where, bodyParam.Name)
		}
		http.BodyType = "form"
		http.BodyText = ""
		http.FormRows = formRows
		if mediaTypeBase(contentType) == "multipart/form-data" {
			ctx.warn("multipartDegraded", where, contentType)
		}
		return
	}

	if bodyParam != nil {
		http.BodyType = bodyTypeForContentType(contentType)
		switch {
		case bodyParam.HasExample:
			http.BodyText = clampBody(swaggerBodyExample(bodyParam.ExampleValue, http.BodyType))
		case http.BodyType == "json":
			sample := r.sample(bodyParam.Schema, 0, map[string]bool{})
			if sample == nil {
				http.BodyText = "{}"
			} else {
				http.BodyText = clampBody(prettyJSON(sample, "{}"))
			}
		default:
			http.BodyText = clampBody(sampleText(r.sample(bodyParam.Schema, 0, map[string]bool{})))
		}
	}
	if !hasForm {
		return
	}
	if http.BodyType == "none" {
		http.BodyType = "form"
	}
	http.FormRows = formRows
	if mediaTypeBase(contentType) == "multipart/form-data" {
		ctx.warn("multipartDegraded", where, contentType)
	}
}

// swaggerBodyExample 把参数上的示例值转成正文文本。
//
// 我们自己的导出对 JSON body 写的是结构化值（对象/数组/数字/布尔/null），对文本类
// body 写的是正文原文；两种形式都要能还原成"可以直接发送的正文"。
func swaggerBodyExample(value any, bodyType string) string {
	if bodyType == "json" {
		return prettyJSON(value, "{}")
	}
	return sampleText(value)
}

func bodyTypeForContentType(contentType string) string {
	base := mediaTypeBase(contentType)
	switch {
	case isJSONMedia(base):
		return "json"
	case isFormMediaType(base):
		return "form"
	case strings.HasPrefix(base, "text/"):
		return "text"
	case strings.Contains(base, "xml"):
		return "xml"
	}
	return "none"
}

// isFormMediaType 判断 media type 是否由表单参数表达（urlencoded / multipart）。
func isFormMediaType(value string) bool {
	base := mediaTypeBase(value)
	return base == "application/x-www-form-urlencoded" || base == "multipart/form-data"
}

func stringList(value any) []string {
	if single := strings.TrimSpace(asString(value)); single != "" {
		return []string{single}
	}
	raw := asSlice(value)
	if raw == nil {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		if text := strings.TrimSpace(asString(entry)); text != "" {
			out = append(out, text)
		}
	}
	return out
}

// basicAuthValue 把用户名密码编成 `Basic` 头；凭据里带模板时不编码：
// 编码会得到一个永远对不上的占位串，不如把模板原样留给变量替换。
func basicAuthValue(username, password string) (string, bool) {
	if strings.Contains(username, "{{") || strings.Contains(password, "{{") {
		return "Basic {{" + username + "}}:{{" + password + "}}", false
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+password)), true
}

// ensureQueryParam 只在没有同名参数时追加。
func ensureQueryParam(http *values.HTTPRequest, name, value string) {
	for _, row := range http.Params {
		if row.Name == name {
			return
		}
	}
	http.Params = append(http.Params, values.KeyValue{Name: name, Value: value})
}

// normalizeMethod 判断方法能否写进 OpenAPI path item。
func openAPIPathMethods() map[string]bool {
	methods := make(map[string]bool, len(openAPIHTTPMethods))
	for _, method := range openAPIHTTPMethods {
		methods[method] = true
	}
	return methods
}

// urlOrigin 取 URL 的 origin，用于 OpenAPI servers 合并。
func urlOrigin(rawURL string) (string, *url.URL, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return "", nil, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", nil, false
	}
	return scheme + "://" + parsed.Host, parsed, true
}
