package collection

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// Build 把一批已保存请求生成集合文档。
//
// 语法由 params.Syntax 决定：OpenAPI / Swagger 可以输出 JSON 或 YAML，
// Postman 集合只有 JSON 一种形态（.postman_collection.json）。
func Build(params values.ExportParams) (*values.ExportResult, *apperr.Error) {
	target := strings.ToLower(strings.TrimSpace(params.Target))
	switch target {
	case "openapi3", "openapi31", "swagger2", "postman":
	default:
		return nil, apperr.Invalid(`Unsupported export target %q; use "openapi3", "openapi31", "swagger2" or "postman".`, params.Target)
	}
	if len(params.Items) == 0 {
		return nil, apperr.Invalid("There are no requests to export.")
	}
	if len(params.Items) > MaxRequests {
		return nil, apperr.Invalid("Too many requests to export (%d); the limit is %d.", len(params.Items), MaxRequests)
	}
	title := collapseSpaces(params.Title)
	if title == "" {
		title = "API Tester export"
	}

	var result *values.ExportResult
	var failure *apperr.Error
	switch target {
	case "openapi3", "openapi31":
		result, failure = buildOpenAPI(params, title)
	case "swagger2":
		result, failure = buildSwagger2(params, title)
	default:
		result, failure = buildPostman(params, title)
	}
	if failure != nil {
		return nil, failure
	}
	if len(result.Content) > MaxExportBytes {
		return nil, apperr.Invalid(
			"The exported document is %d bytes; the limit is %d bytes. Export fewer requests.",
			len(result.Content),
			MaxExportBytes,
		)
	}
	return result, nil
}

// splitExportURL 把请求地址拆成 servers 基址与 pathname。
//
// 除了标准 URL，还支持 `{{baseUrl}}/users` 这种变量模板：变量能力（#7）已经就位，
// 导出时把模板前缀当作 server 原样保留，再导入就能还原同一个地址——比直接跳过
// 一条"明明能发"的请求更符合预期。
// exportSyntax 只认 json / yaml；其它值一律按 json 处理。
func exportSyntax(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "yaml") || strings.EqualFold(strings.TrimSpace(raw), "yml") {
		return "yaml"
	}
	return "json"
}

func exportExtension(syntax string) string {
	if syntax == "yaml" {
		return "yaml"
	}
	return "json"
}

// encodeDocument 把文档写成指定语法；YAML 用 yaml.v3，键按字典序输出，结果稳定。
func encodeDocument(document map[string]any, syntax string) (string, *apperr.Error) {
	if syntax == "yaml" {
		data, err := yaml.Marshal(document)
		if err != nil {
			return "", apperr.Internal("Cannot encode the document as YAML: %s", err.Error())
		}
		return string(data), nil
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return "", apperr.Internal("Cannot encode the document as JSON: %s", err.Error())
	}
	return string(data) + "\n", nil
}

func splitExportURL(rawURL string) (string, string, bool) {
	if origin, parsed, ok := urlOrigin(rawURL); ok {
		// EscapedPath 保留 `%2F`、`%3F`、`%23` 等转义：用 Path 会把它们解码成
		// `/`、`?`、`#`，请求路径的结构就变了。
		pathname := parsed.EscapedPath()
		// 路径模板 `{id}` 会被 EscapedPath 转义成 `%7Bid%7D`，但 OpenAPI 的
		// 路径参数语法要的就是花括号本身，这里只还原模板里的那一对。
		if pathParameterPattern.MatchString(parsed.Path) {
			pathname = pathTemplateBraceRestorer.Replace(pathname)
		}
		if pathname == "" {
			pathname = "/"
		}
		return origin, pathname, true
	}
	return splitTemplatedURL(strings.TrimSpace(rawURL))
}

// splitTemplatedURL 处理带 `{{name}}` 模板的地址。
//
// `url.Parse` 不接受 host 里的 `{`，所以模板地址必须自己拆。三种形态都要认：
//   - `{{baseUrl}}/users`：整个变量就是 server 基址；
//   - `https://{{host}}/x`、`http://{{host}}:{{port}}/x`：含模板的 authority 整体作为基址；
//   - `{{scheme}}://{{host}}/x`：scheme 也是模板，按第一个 `}}` 切分会把它切坏。
func splitTemplatedURL(raw string) (string, string, bool) {
	if token, after, ok := leadingTemplate(raw); ok && !strings.HasPrefix(after, "://") {
		pathname, ok := trimURLPath(after)
		if !ok {
			return "", "", false
		}
		return token, pathname, true
	}

	prefix, rest := "", raw
	lowered := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lowered, "https://"):
		prefix, rest = raw[:8], raw[8:]
	case strings.HasPrefix(lowered, "http://"):
		prefix, rest = raw[:7], raw[7:]
	default:
		token, after, ok := leadingTemplate(raw)
		if !ok || !strings.HasPrefix(after, "://") {
			return "", "", false
		}
		prefix, rest = token+"://", after[3:]
	}

	authority := rest
	remainder := ""
	if index := strings.IndexAny(rest, "/?#"); index >= 0 {
		authority, remainder = rest[:index], rest[index:]
	}
	authority = strings.TrimSpace(authority)
	// 没有模板的地址走到这里说明 url.Parse 也不认，交给调用方报 invalidUrl。
	if authority == "" || !strings.Contains(authority, "{{") {
		return "", "", false
	}
	pathname, ok := trimURLPath(remainder)
	if !ok {
		return "", "", false
	}
	return prefix + authority, pathname, true
}

// leadingTemplate 取出开头的 `{{name}}` 与它后面的剩余部分。
func leadingTemplate(raw string) (string, string, bool) {
	if !strings.HasPrefix(raw, "{{") {
		return "", "", false
	}
	end := strings.Index(raw, "}}")
	if end < 0 {
		return "", "", false
	}
	return raw[:end+2], raw[end+2:], true
}

// trimURLPath 去掉查询串与锚点，返回以 `/` 开头的路径；非路径开头时判为非法。
func trimURLPath(value string) (string, bool) {
	pathname := value
	if hash := strings.IndexByte(pathname, '#'); hash >= 0 {
		pathname = pathname[:hash]
	}
	if query := strings.IndexByte(pathname, '?'); query >= 0 {
		pathname = pathname[:query]
	}
	if pathname == "" {
		return "/", true
	}
	if !strings.HasPrefix(pathname, "/") {
		return "", false
	}
	return pathname, true
}

// normalizeExportBodyType 把前端的 bodyType 收敛成导出能表达的四种。
func normalizeExportBodyType(bodyType string) string {
	switch strings.ToLower(strings.TrimSpace(bodyType)) {
	case "json":
		return "json"
	case "form":
		return "form"
	case "multipart":
		return "multipart"
	case "text":
		return "text"
	case "xml":
		return "xml"
	}
	return "none"
}

// pathParameterPattern 匹配路径模板里的 `{name}`。
var pathParameterPattern = regexp.MustCompile(`\{([^{}]+)\}`)

// pathTemplateBraceRestorer 把 EscapedPath 转义掉的花括号还原（大小写两种写法）。
var pathTemplateBraceRestorer = strings.NewReplacer(
	"%7B", "{", "%7b", "{", "%7D", "}", "%7d", "}",
)

// pathParameterNames 按出现顺序取路径参数名（去重）。
//
// 导出的文档必须为每个 `{param}` 声明 `in: path`，否则产出的规范不合规，
// 其它工具会把它当成普通路径字符串。
func pathParameterNames(pathname string) []string {
	names := make([]string, 0, 2)
	for _, match := range pathParameterPattern.FindAllStringSubmatch(pathname, -1) {
		name := strings.TrimSpace(match[1])
		if name == "" || strings.Contains(name, "/") {
			continue
		}
		seen := false
		for _, existing := range names {
			if existing == name {
				seen = true
				break
			}
		}
		if !seen {
			names = append(names, name)
		}
	}
	return names
}

// openAPIPathParameter 生成 OpenAPI 3 的路径参数声明。
func openAPIPathParameter(name string) map[string]any {
	return map[string]any{
		"name":     name,
		"in":       "path",
		"required": true,
		"schema":   map[string]any{"type": "string"},
	}
}

// swagger2PathParameter 生成 Swagger 2 的路径参数声明（类型写在参数上）。
func swagger2PathParameter(name string) map[string]any {
	return map[string]any{
		"name":     name,
		"in":       "path",
		"required": true,
		"type":     "string",
	}
}

// ---------------------------------------------------------------------------
// OpenAPI 3.0 导出
// ---------------------------------------------------------------------------

// buildSwagger2 生成 Swagger 2.0 文档。
//
// 和 OpenAPI 3 的差别集中在三处：
// - 没有 servers，只有 host / basePath / schemes 三段；
// - 请求体不是 requestBody，而是 parameters 里一个 in: body 的参数；
// - 表单字段是 in: formData 的参数，类型写在参数上。
// 其余（tags 存目录、secret 不导出）与 OpenAPI 保持一致。
func buildSwagger2(params values.ExportParams, title string) (*values.ExportResult, *apperr.Error) {
	ctx := newParseContext("swagger2", title)
	syntax := exportSyntax(params.Syntax)
	result := &values.ExportResult{
		Target: "swagger2",
		// Swagger 2.0 §6.2 的约定是 swagger.json；YAML 形态同理。
		FileName: "swagger." + exportExtension(syntax),
	}
	paths := map[string]any{}
	methods := openAPIPathMethods()
	host, scheme, templated := "", "", ""
	for _, item := range params.Items {
		if item.Protocol != "http" || item.HTTP == nil {
			ctx.skip("skippedProtocol", item.Name, item.Protocol)
			continue
		}
		method := strings.ToLower(strings.TrimSpace(item.HTTP.Method))
		if !methods[method] {
			ctx.skip("unsupportedMethod", item.Name, item.HTTP.Method)
			continue
		}
		origin, pathname, ok := splitExportURL(item.HTTP.URL)
		if !ok {
			ctx.skip("invalidUrl", item.Name, item.HTTP.URL)
			continue
		}
		switch {
		case strings.Contains(origin, "{{"):
			// Swagger 2 装不下变量形式的基础地址（`https://{{host}}` 也装不下，
			// url.Parse 会直接拒绝），统一用扩展字段保住整段 origin，导入时再还原。
			if templated == "" {
				templated = origin
			} else if templated != origin {
				ctx.warn("duplicateServer", origin, item.Name)
			}
		case host == "":
			if parsed, err := url.Parse(origin); err == nil && parsed.Host != "" {
				host, scheme = parsed.Host, strings.ToLower(parsed.Scheme)
			}
		case host != "" && origin != scheme+"://"+host:
			ctx.warn("duplicateServer", origin, item.Name)
		}
		entry := asMap(paths[pathname])
		if entry == nil {
			entry = map[string]any{}
			paths[pathname] = entry
		}
		if _, exists := entry[method]; exists {
			ctx.warn("duplicateOperation", pathname, item.Name)
		}
		entry[method] = buildSwagger2Operation(ctx, item, pathname)
		result.Exported++
	}

	document := map[string]any{
		"swagger": "2.0",
		"info":    map[string]any{"title": title, "version": "1.0.0"},
		"paths":   paths,
	}
	if host != "" {
		document["host"] = host
		if scheme != "" {
			document["schemes"] = []any{scheme}
		}
	} else if templated != "" {
		document["x-dbx-server"] = templated
	}
	if variables := openapiExportVariables(params.Variables); len(variables) > 0 {
		document["x-dbx-variables"] = variables
	}
	result.SecretsOmitted = secretVariableCount(params.Variables)
	content, encodeFailure := encodeDocument(document, syntax)
	if encodeFailure != nil {
		return nil, encodeFailure
	}
	result.Content = content
	result.Skipped = ctx.plan.Skipped
	result.Warnings = ctx.plan.Warnings
	return result, nil
}

func buildSwagger2Operation(ctx *parseContext, item values.ExportItem, where string) map[string]any {
	http := item.HTTP
	operation := map[string]any{
		"summary":   operationSummary(item),
		"responses": map[string]any{"200": map[string]any{"description": "OK"}},
	}
	if folder := normalizeFolder(item.Folder); folder != "" {
		operation["tags"] = []any{folder}
	}

	_, inlineQuery := splitQueryRows(http.URL)
	queryRows := make([]values.KeyValue, 0, len(inlineQuery)+len(http.Params))
	for _, row := range inlineQuery {
		queryRows = appendUniqueRow(queryRows, row)
	}
	for _, row := range http.Params {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		queryRows = appendUniqueRow(queryRows, values.KeyValue{Name: name, Value: row.Value})
	}

	parameters := make([]any, 0, len(queryRows)+len(http.Headers))
	// 路径模板里的 `{param}` 必须有 in: path 声明，Swagger 2 与 OpenAPI 3 一样。
	for _, name := range pathParameterNames(where) {
		parameters = append(parameters, swagger2PathParameter(name))
	}
	for _, row := range queryRows {
		parameters = append(parameters, swagger2ValueParam("query", row))
	}
	for _, row := range http.Headers {
		name := strings.TrimSpace(row.Name)
		if name == "" || strings.EqualFold(name, "content-type") {
			continue
		}
		parameters = append(parameters, swagger2ValueParam("header", values.KeyValue{Name: name, Value: row.Value}))
	}

	bodyType := normalizeExportBodyType(http.BodyType)
	consumes := ""
	switch bodyType {
	case "json":
		raw := strings.TrimSpace(http.BodyText)
		if raw != "" {
			var example any
			if err := json.Unmarshal([]byte(raw), &example); err != nil {
				ctx.warn("invalidJsonBody", item.Name, where)
				example = raw
			}
			parameters = append(parameters, map[string]any{
				"name":     "body",
				"in":       "body",
				"required": true,
				"schema":   schemaForValue(example, 0),
				// Swagger 2 没有 requestBody，示例值只能挂在 body 参数上；
				// 不写它，再导入时只能按 schema 生成 `string` / `0` 占位值。
				"example": example,
			})
			consumes = "application/json"
		}
	case "text", "xml":
		if strings.TrimSpace(http.BodyText) != "" {
			contentType := "text/plain"
			if bodyType == "xml" {
				contentType = "application/xml"
			}
			parameters = append(parameters, map[string]any{
				"name":     "body",
				"in":       "body",
				"required": true,
				"schema":   map[string]any{"type": "string"},
				"example":  http.BodyText,
			})
			consumes = contentType
		}
	case "form", "multipart":
		consumes = "application/x-www-form-urlencoded"
		if bodyType == "multipart" {
			consumes = "multipart/form-data"
		}
		for _, row := range http.FormRows {
			if strings.EqualFold(row.Kind, "file") {
				ctx.warn("multipartFilesDropped", item.Name, row.Name)
				continue
			}
			name := strings.TrimSpace(row.Name)
			if name == "" {
				continue
			}
			parameters = append(parameters, map[string]any{
				"name":     name,
				"in":       "formData",
				"required": false,
				"type":     "string",
				"default":  row.Value,
			})
		}
	}

	if len(parameters) > 0 {
		operation["parameters"] = parameters
	}
	if consumes != "" {
		operation["consumes"] = []any{consumes}
	}
	return operation
}

// swagger2ValueParam 生成 query / header 参数：Swagger 2 把类型写在参数上，
// 没有值的表达式，示例值用 default 传递（导入时会读回成参数值）。
func swagger2ValueParam(in string, row values.KeyValue) map[string]any {
	param := map[string]any{
		"name":     row.Name,
		"in":       in,
		"required": false,
		"type":     "string",
	}
	if row.Value != "" {
		param["default"] = row.Value
	}
	return param
}

func buildOpenAPI(params values.ExportParams, title string) (*values.ExportResult, *apperr.Error) {
	// 3.0 与 3.1 共用同一套生成逻辑：两者在本插件能表达的范围内（路径、参数、
	// JSON/表单正文、servers）写法一致，唯一差别是根文档的版本号。
	version := "3.0.3"
	target := "openapi3"
	if strings.EqualFold(strings.TrimSpace(params.Target), "openapi31") {
		version = "3.1.0"
		target = "openapi31"
	}
	ctx := newParseContext(target, title)
	syntax := exportSyntax(params.Syntax)
	result := &values.ExportResult{
		Target: target,
		// OAS 3.0/3.1 §4.3：根文档建议就叫 openapi.json / openapi.yaml。
		FileName: "openapi." + exportExtension(syntax),
	}
	servers := make([]string, 0, 2)
	seenServers := map[string]bool{}
	paths := map[string]any{}
	methods := openAPIPathMethods()

	for _, item := range params.Items {
		if item.Protocol != "http" || item.HTTP == nil {
			ctx.skip("skippedProtocol", item.Name, item.Protocol)
			continue
		}
		method := strings.ToLower(strings.TrimSpace(item.HTTP.Method))
		if !methods[method] {
			ctx.skip("unsupportedMethod", item.Name, item.HTTP.Method)
			continue
		}
		origin, pathname, ok := splitExportURL(item.HTTP.URL)
		if !ok {
			ctx.skip("invalidUrl", item.Name, item.HTTP.URL)
			continue
		}
		if !seenServers[origin] {
			seenServers[origin] = true
			servers = append(servers, origin)
		}
		entry := asMap(paths[pathname])
		if entry == nil {
			entry = map[string]any{}
			paths[pathname] = entry
		}
		if _, exists := entry[method]; exists {
			ctx.warn("duplicateOperation", pathname, item.Name)
		}
		// 多 host 的请求必须在 operation 级带自己的 servers：只把 origin 写进
		// 文档级 servers 时，导入侧只能取第一个，跨主机请求会被悄悄改到别的主机。
		operationServer := ""
		if origin != servers[0] {
			operationServer = origin
		}
		entry[method] = buildOpenAPIOperation(ctx, item, pathname, operationServer)
		result.Exported++
	}

	document := map[string]any{
		"openapi": version,
		"info":    map[string]any{"title": title, "version": "1.0.0"},
		"paths":   paths,
	}
	if len(servers) > 0 {
		list := make([]any, 0, len(servers))
		for _, server := range servers {
			list = append(list, map[string]any{"url": server})
		}
		document["servers"] = list
	}
	// OpenAPI 没有"集合变量"这个概念，环境只能挂到扩展字段里；
	// 用 x- 前缀不违反规范，其它工具导入时会忽略。
	if variables := openapiExportVariables(params.Variables); len(variables) > 0 {
		document["x-dbx-variables"] = variables
	}
	result.SecretsOmitted = secretVariableCount(params.Variables)
	content, encodeFailure := encodeDocument(document, syntax)
	if encodeFailure != nil {
		return nil, encodeFailure
	}
	result.Content = content
	result.Skipped = ctx.plan.Skipped
	result.Warnings = ctx.plan.Warnings
	return result, nil
}

func buildOpenAPIOperation(ctx *parseContext, item values.ExportItem, pathname, operationServer string) map[string]any {
	http := item.HTTP
	operation := map[string]any{
		"summary":   operationSummary(item),
		"responses": map[string]any{"200": map[string]any{"description": "OK"}},
	}
	if folder := normalizeFolder(item.Folder); folder != "" {
		// 用 tag 保存目录归属：导入时把 tags[0] 还原成目录，导出再导入不会丢层级。
		operation["tags"] = []any{folder}
	}
	if operationServer != "" {
		operation["servers"] = []any{map[string]any{"url": operationServer}}
	}

	// URL 里的内联查询串也是请求的一部分：先拆成参数行，再和 params 去重合并，
	// 导出到 OpenAPI 的 parameters 才不会漏掉 `?page=2` 这类写法。
	_, inlineQuery := splitQueryRows(http.URL)
	queryRows := make([]values.KeyValue, 0, len(inlineQuery)+len(http.Params))
	for _, row := range inlineQuery {
		queryRows = appendUniqueRow(queryRows, row)
	}
	for _, row := range http.Params {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		queryRows = appendUniqueRow(queryRows, values.KeyValue{Name: name, Value: row.Value})
	}
	parameters := make([]any, 0, len(queryRows)+len(http.Headers))
	// 路径模板里的每个 `{param}` 都要显式声明成 in: path，否则文档不合规。
	for _, name := range pathParameterNames(pathname) {
		parameters = append(parameters, openAPIPathParameter(name))
	}
	for _, row := range queryRows {
		parameters = append(parameters, map[string]any{
			"name":     row.Name,
			"in":       "query",
			"required": false,
			"schema":   map[string]any{"type": "string"},
			"example":  row.Value,
		})
	}
	for _, row := range http.Headers {
		name := strings.TrimSpace(row.Name)
		// Content-Type 由 requestBody 的 media type 表达，重复写出会互相矛盾。
		if name == "" || strings.EqualFold(name, "content-type") {
			continue
		}
		parameters = append(parameters, map[string]any{
			"name":     name,
			"in":       "header",
			"required": false,
			"schema":   map[string]any{"type": "string"},
			"example":  row.Value,
		})
	}
	if len(parameters) > 0 {
		operation["parameters"] = parameters
	}

	if body := buildOpenAPIRequestBody(ctx, item, pathname); body != nil {
		operation["requestBody"] = body
	}
	return operation
}

func operationSummary(item values.ExportItem) string {
	name := collapseSpaces(item.Name)
	if name != "" {
		return truncateRunes(name, 120)
	}
	return requestDisplayName("", "", item.HTTP.Method, item.HTTP.URL)
}

func buildOpenAPIRequestBody(ctx *parseContext, item values.ExportItem, where string) map[string]any {
	http := item.HTTP
	switch normalizeExportBodyType(http.BodyType) {
	case "json":
		raw := strings.TrimSpace(http.BodyText)
		if raw == "" {
			return nil
		}
		var example any
		if err := json.Unmarshal([]byte(raw), &example); err != nil {
			// 正文不是合法 JSON 时仍然导出：把它当作字符串示例，并在结果里说明，
			// 用户据此知道再导入回的正文会变成字符串而不是对象。
			ctx.warn("invalidJsonBody", item.Name, where)
			example = raw
		}
		media := map[string]any{
			"schema":  schemaForValue(example, 0),
			"example": example,
		}
		return requestBodyWith("application/json", media)
	case "form", "multipart":
		mediaType := "application/x-www-form-urlencoded"
		if normalizeExportBodyType(http.BodyType) == "multipart" {
			mediaType = "multipart/form-data"
		}
		properties := map[string]any{}
		for _, row := range http.FormRows {
			name := strings.TrimSpace(row.Name)
			if name == "" {
				continue
			}
			if strings.EqualFold(row.Kind, "file") {
				// 文件内容写不进文档，但"这里是个文件"能表达：binary 占位让
				// 再导入时仍然识别成文件字段，而不是凭空少掉一行。
				properties[name] = map[string]any{"type": "string", "format": "binary"}
				continue
			}
			properties[name] = map[string]any{"type": "string", "example": row.Value}
		}
		if len(properties) == 0 {
			return nil
		}
		return requestBodyWith(mediaType, map[string]any{
			"schema": map[string]any{"type": "object", "properties": properties},
		})
	case "text":
		if strings.TrimSpace(http.BodyText) == "" {
			return nil
		}
		return requestBodyWith("text/plain", map[string]any{
			"schema":  map[string]any{"type": "string"},
			"example": http.BodyText,
		})
	case "xml":
		if strings.TrimSpace(http.BodyText) == "" {
			return nil
		}
		return requestBodyWith("application/xml", map[string]any{
			"schema":  map[string]any{"type": "string"},
			"example": http.BodyText,
		})
	}
	return nil
}

func requestBodyWith(mediaType string, media map[string]any) map[string]any {
	return map[string]any{
		"content": map[string]any{mediaType: media},
	}
}

// schemaForValue 从 JSON 值反推一个最小 schema。
//
// 导入时优先用 media.example，所以这里不追求覆盖所有复杂类型；它只是让导出的
// 文档在 Swagger UI 等工具里看起来完整一些。
func schemaForValue(value any, depth int) map[string]any {
	if depth > 6 {
		return map[string]any{}
	}
	switch typed := value.(type) {
	case nil:
		return map[string]any{}
	case string:
		return map[string]any{"type": "string"}
	case bool:
		return map[string]any{"type": "boolean"}
	case float64, int, int64:
		return map[string]any{"type": "number"}
	case []any:
		item := map[string]any{}
		if len(typed) > 0 {
			item = schemaForValue(typed[0], depth+1)
		}
		return map[string]any{"type": "array", "items": item}
	case map[string]any:
		properties := make(map[string]any, len(typed))
		for index, name := range sortedKeys(typed) {
			if index >= maxSampleProps {
				break
			}
			properties[name] = schemaForValue(typed[name], depth+1)
		}
		return map[string]any{"type": "object", "properties": properties}
	}
	return map[string]any{}
}

// ---------------------------------------------------------------------------
// Postman v2.1 导出
// ---------------------------------------------------------------------------

// postmanFolder 是导出时的目录树节点；path 只作为内部 key，不写进文档。
type postmanFolder struct {
	name     string
	order    []string
	children map[string]*postmanFolder
	items    []any
}

func newPostmanFolder(name string) *postmanFolder {
	return &postmanFolder{name: name, children: map[string]*postmanFolder{}}
}

// ensure 按 "a/b/c" 创建（或复用）目录节点，返回最深层节点。
//
// 空目录名表示"根级请求"：直接返回根节点，不能建一个 name 为空的子目录——
// 它写进文档后再导入会被补成 "Folder"，与真实的同名目录混在一起。
func (f *postmanFolder) ensure(folder string, ctx *parseContext) (*postmanFolder, bool) {
	node := f
	if strings.TrimSpace(folder) == "" {
		return node, true
	}
	path := ""
	for _, segment := range strings.Split(folder, "/") {
		path = joinFolder(path, segment)
		if folderDepth(path) > MaxFolderDepth {
			ctx.skip("tooDeep", folder, segment)
			return nil, false
		}
		child, ok := node.children[path]
		if !ok {
			child = newPostmanFolder(segment)
			node.children[path] = child
			node.order = append(node.order, path)
		}
		node = child
	}
	return node, true
}

// toJSON 输出 Postman 的 item 数组：目录在前，请求在后，两层都保持稳定顺序。
func (f *postmanFolder) toJSON() []any {
	items := make([]any, 0, len(f.order)+len(f.items))
	for _, path := range f.order {
		child := f.children[path]
		items = append(items, map[string]any{"name": child.name, "item": child.toJSON()})
	}
	items = append(items, f.items...)
	return items
}

func buildPostman(params values.ExportParams, title string) (*values.ExportResult, *apperr.Error) {
	ctx := newParseContext("postman", title)
	result := &values.ExportResult{
		Target: "postman",
		// Postman 导出约定：<name>.postman_collection.json，导入时一眼能认出是集合。
		FileName: safeFileName(title, "api") + ".postman_collection.json",
	}
	root := newPostmanFolder("")
	for _, item := range params.Items {
		if item.Protocol != "http" || item.HTTP == nil {
			ctx.skip("skippedProtocol", item.Name, item.Protocol)
			continue
		}
		folder, ok := root.ensure(normalizeFolder(item.Folder), ctx)
		if !ok {
			continue
		}
		if entry, ok := buildPostmanItem(ctx, item); ok {
			folder.items = append(folder.items, entry)
			result.Exported++
		}
	}

	info := map[string]any{
		"name":   title,
		"schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json",
	}
	document := map[string]any{
		"info": info,
		"item": root.toJSON(),
	}
	if variables := postmanExportVariables(params.Variables); len(variables) > 0 {
		document["variable"] = variables
	}
	result.SecretsOmitted = secretVariableCount(params.Variables)
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, apperr.Internal("Cannot encode the Postman collection: %s", err.Error())
	}
	result.Content = string(data) + "\n"
	result.Skipped = ctx.plan.Skipped
	result.Warnings = ctx.plan.Warnings
	return result, nil
}

func buildPostmanItem(ctx *parseContext, item values.ExportItem) (map[string]any, bool) {
	http := item.HTTP
	rawURL := strings.TrimSpace(http.URL)
	if rawURL == "" {
		ctx.skip("invalidUrl", item.Name, "")
		return nil, false
	}

	// raw 与 query 描述同一段地址：先把 URL 里已有的查询串解析成参数行，再和
	// params 合并去重，最后统一写回 raw + 结构化 query。这样导出再导入不会
	// 出现 `?page=2&page=2`，Postman 里也能看到参数表。
	base, queryRows := splitQueryRows(rawURL)
	for _, row := range http.Params {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		queryRows = appendUniqueRow(queryRows, values.KeyValue{Name: name, Value: row.Value})
	}
	raw := base
	query := make([]any, 0, len(queryRows))
	for index, row := range queryRows {
		separator := "&"
		if index == 0 {
			separator = "?"
		}
		raw += separator + url.QueryEscape(row.Name) + "=" + url.QueryEscape(row.Value)
		query = append(query, map[string]any{"key": row.Name, "value": row.Value})
	}
	urlValue := map[string]any{"raw": raw}
	if len(query) > 0 {
		urlValue["query"] = query
	}

	headers := make([]any, 0, len(http.Headers))
	for _, row := range http.Headers {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		headers = append(headers, map[string]any{"key": name, "value": row.Value, "type": "text"})
	}

	request := map[string]any{
		"method": strings.ToUpper(strings.TrimSpace(http.Method)),
		"url":    urlValue,
	}
	if len(headers) > 0 {
		request["header"] = headers
	}
	if body, ok := buildPostmanBody(ctx, item); ok {
		request["body"] = body
	}

	name := collapseSpaces(item.Name)
	if name == "" {
		name = requestDisplayName("", "", http.Method, http.URL)
	}
	return map[string]any{"name": truncateRunes(name, 120), "request": request}, true
}

func buildPostmanBody(ctx *parseContext, item values.ExportItem) (map[string]any, bool) {
	http := item.HTTP
	switch normalizeExportBodyType(http.BodyType) {
	case "json":
		return rawPostmanBody(http.BodyText, "json")
	case "text":
		return rawPostmanBody(http.BodyText, "text")
	case "xml":
		return rawPostmanBody(http.BodyText, "xml")
	case "form", "multipart":
		multipart := normalizeExportBodyType(http.BodyType) == "multipart"
		rows := make([]any, 0, len(http.FormRows))
		for _, row := range http.FormRows {
			name := strings.TrimSpace(row.Name)
			if strings.EqualFold(row.Kind, "file") {
				if name == "" {
					name = "file"
				}
				if multipart {
					// formdata 能表达"文件字段"本身（src 为空表示未选择文件），
					// 再导入时会被识别成文件字段并提示用户补选。
					rows = append(rows, map[string]any{"key": name, "type": "file", "src": []any{}})
					continue
				}
				ctx.warn("multipartFilesDropped", item.Name, name)
				continue
			}
			if name == "" {
				continue
			}
			rows = append(rows, map[string]any{"key": name, "value": row.Value, "type": "text"})
		}
		if len(rows) == 0 {
			return nil, false
		}
		if multipart {
			return map[string]any{"mode": "formdata", "formdata": rows}, true
		}
		return map[string]any{"mode": "urlencoded", "urlencoded": rows}, true
	}
	return nil, false
}

func rawPostmanBody(text, language string) (map[string]any, bool) {
	if strings.TrimSpace(text) == "" {
		return nil, false
	}
	return map[string]any{
		"mode": "raw",
		"raw":  text,
		"options": map[string]any{
			"raw": map[string]any{"language": language},
		},
	}, true
}

// splitQueryRows 把 URL 里已有的查询串拆成参数行，返回去掉查询串的基址。
//
// 导出的 Postman 请求统一用"基址 + 参数行"表达，和导入侧的分拆规则对称。
func splitQueryRows(rawURL string) (string, []values.KeyValue) {
	index := strings.IndexByte(rawURL, '?')
	if index < 0 {
		return rawURL, nil
	}
	base := rawURL[:index]
	query := rawURL[index+1:]
	if hash := strings.IndexByte(query, '#'); hash >= 0 {
		query = query[:hash]
	}
	rows := make([]values.KeyValue, 0, 4)
	for _, pair := range strings.Split(query, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		decodedName, nameErr := url.QueryUnescape(name)
		if nameErr != nil {
			decodedName = name
		}
		decodedValue, valueErr := url.QueryUnescape(value)
		if valueErr != nil {
			decodedValue = value
		}
		if strings.TrimSpace(decodedName) == "" {
			continue
		}
		rows = append(rows, values.KeyValue{Name: decodedName, Value: decodedValue})
	}
	return base, rows
}

// appendUniqueRow 去重同名同值的参数，避免 URL 与 params 各写一遍时导出两份。
func appendUniqueRow(rows []values.KeyValue, row values.KeyValue) []values.KeyValue {
	for _, existing := range rows {
		if existing.Name == row.Name && existing.Value == row.Value {
			return rows
		}
	}
	return append(rows, row)
}

// secretVariableCount 统计因 secret 被跳过的变量条数。
//
// secret 永远不落进导出物，但"集合里少了几个变量"必须让用户看得见，
// 否则他会在导入后才发现 {{token}} 全都缺值。
func secretVariableCount(variables []values.ExportVariable) int {
	count := 0
	for _, variable := range variables {
		if strings.TrimSpace(variable.Name) == "" {
			continue
		}
		if variable.Secret {
			count++
		}
	}
	return count
}

// openapiExportVariables 把环境变量挂到扩展字段上，secret 永远不导出。
func openapiExportVariables(variables []values.ExportVariable) map[string]any {
	out := map[string]any{}
	for _, variable := range variables {
		name := strings.TrimSpace(variable.Name)
		if name == "" || variable.Secret {
			continue
		}
		out[name] = variable.Value
	}
	return out
}

// postmanExportVariables 生成集合级变量；secret 永远不导出。
func postmanExportVariables(variables []values.ExportVariable) []any {
	out := make([]any, 0, len(variables))
	for _, variable := range variables {
		name := strings.TrimSpace(variable.Name)
		if name == "" || variable.Secret {
			continue
		}
		out = append(out, map[string]any{"key": name, "value": variable.Value, "type": "default"})
	}
	return out
}
