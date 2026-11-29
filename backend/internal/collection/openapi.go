package collection

import (
	"encoding/base64"
	"fmt"
	"net/url"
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
type refResolver struct {
	doc map[string]any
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
	for _, key := range []string{"allOf", "oneOf", "anyOf"} {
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
		params = append(params, apiParameter{
			Name:     name,
			In:       in,
			Example:  parameterExample(mapping, r),
			Required: asBool(mapping["required"]),
			Type:     strings.ToLower(strings.TrimSpace(asString(mapping["type"]))),
			Schema:   mapping["schema"],
		})
	}
	return params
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
				rawURL = strings.ReplaceAll(rawURL, "{"+param.Name+"}", param.Example)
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

func lookupMediaType(content map[string]any, wanted string) (map[string]any, bool) {
	if media := asMap(content[wanted]); media != nil {
		return media, true
	}
	for key, value := range content {
		if strings.EqualFold(key, wanted) {
			if media := asMap(value); media != nil {
				return media, true
			}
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
	resolver := &refResolver{doc: doc}
	ctx := newParseContext("openapi3", collectionTitle(doc, "OpenAPI"))
	base := openAPIBaseURL(doc)
	ctx.plan.BaseURL = base
	if base == "" {
		ctx.warn("missingServer", "servers", "")
	}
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
		shared := resolver.parameters(asSlice(item["parameters"]), ctx, path)
		for _, method := range openAPIHTTPMethods {
			operation := asMap(item[method])
			if operation == nil {
				continue
			}
			resolver.addOpenAPIOperation(ctx, base, path, method, operation, shared, globalSecurity, securitySchemes)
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

func openAPIBaseURL(doc map[string]any) string {
	servers := asSlice(doc["servers"])
	if len(servers) == 0 {
		return ""
	}
	server := asMap(servers[0])
	base := strings.TrimSpace(asString(server["url"]))
	if base == "" {
		return ""
	}
	// servers 变量用默认值替换：完整建模留到以后（见 issue 的"不在本次范围"）。
	for name, value := range asMap(server["variables"]) {
		defaultValue := asString(asMap(value)["default"])
		base = strings.ReplaceAll(base, "{"+name+"}", defaultValue)
	}
	return base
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
	http.URL = joinURL(base, applyParameters(http, params, path))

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
	switch {
	case isJSONMedia(mediaType):
		http.BodyType = "json"
		http.BodyText = r.jsonBody(media)
	case mediaType == "application/x-www-form-urlencoded":
		http.BodyType = "form"
		rows, _ := r.formRows(media, ctx, where)
		http.FormRows = rows
	case mediaType == "multipart/form-data":
		// 文件上传无法用一次 HTTP 请求的快照表达：降级成 urlencoded 文本字段，
		// 并在预览里说明，用户需要自己改回 multipart 并挂文件。
		http.BodyType = "form"
		rows, hasFile := r.formRows(media, ctx, where)
		http.FormRows = rows
		ctx.warn("multipartDegraded", where, mediaType)
		if hasFile {
			ctx.warn("multipartFilesDropped", where, mediaType)
		}
	case strings.HasPrefix(mediaType, "text/"):
		http.BodyType = "text"
		http.BodyText = r.textBody(media)
	case strings.HasSuffix(mediaType, "+xml") || mediaType == "application/xml":
		http.BodyType = "xml"
		http.BodyText = r.textBody(media)
	default:
		ctx.warn("unsupportedBody", where, mediaType)
	}
}

func isJSONMedia(mediaType string) bool {
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

// ---------------------------------------------------------------------------
// Swagger 2.0
// ---------------------------------------------------------------------------

func parseSwagger(doc map[string]any) (*values.ImportPlan, *apperr.Error) {
	resolver := &refResolver{doc: doc}
	ctx := newParseContext("swagger2", collectionTitle(doc, "Swagger"))
	base := swaggerBaseURL(doc)
	ctx.plan.BaseURL = base
	if base == "" {
		ctx.warn("missingServer", "host", "")
	}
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
	http.URL = joinURL(base, applyParameters(http, params, path))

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
	formRows := make([]values.FormRow, 0, 4)
	hasForm := false
	for _, param := range params {
		switch param.In {
		case "body":
			http.BodyType = bodyTypeForContentType(contentType)
			if http.BodyType == "json" {
				sample := r.sample(param.Schema, 0, map[string]bool{})
				if sample == nil {
					http.BodyText = "{}"
				} else {
					http.BodyText = clampBody(prettyJSON(sample, "{}"))
				}
			} else {
				http.BodyText = clampBody(sampleText(r.sample(param.Schema, 0, map[string]bool{})))
			}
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
	if !hasForm {
		return
	}
	if http.BodyType == "none" {
		http.BodyType = "form"
	}
	http.FormRows = formRows
	if strings.Contains(strings.ToLower(contentType), "multipart/form-data") {
		ctx.warn("multipartDegraded", where, contentType)
	}
}

func bodyTypeForContentType(contentType string) string {
	lower := strings.ToLower(contentType)
	switch {
	case isJSONMedia(lower):
		return "json"
	case strings.Contains(lower, "x-www-form-urlencoded"), strings.Contains(lower, "multipart/form-data"):
		return "form"
	case strings.HasPrefix(lower, "text/"):
		return "text"
	case strings.Contains(lower, "xml"):
		return "xml"
	}
	return "none"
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
