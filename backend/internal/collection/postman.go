package collection

import (
	"regexp"
	"strings"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// Postman Collection v2.1 导入。
//
// 只覆盖请求本身能表达的内容：目录、方法、URL、query、请求头、raw / urlencoded
// 正文与 bearer / basic / apiKey 认证。Collection 级变量转成导入计划里的变量集，
// 由前端创建成环境；folder 级变量不单独建模（先报告，避免默默丢掉）。

// variableTokenPattern 与前端 `{{name}}` 的规则保持一致。
var variableTokenPattern = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.-]+)\s*\}\}`)

func parsePostman(doc map[string]any) (*values.ImportPlan, *apperr.Error) {
	info := asMap(doc["info"])
	if schema := asString(info["schema"]); schema != "" && !strings.Contains(schema, "v2.1") && !strings.Contains(schema, "v2.0") {
		return nil, apperr.Invalid(
			"Unsupported Postman collection schema %q; export the collection as v2.1 and try again.",
			schema,
		)
	}
	ctx := newParseContext("postman", collectionTitle(doc, "Postman collection"))
	ctx.plan.Variables = postmanVariables(asSlice(doc["variable"]))
	items := asSlice(doc["item"])
	if len(items) == 0 {
		return nil, apperr.Invalid("The Postman collection has no items.")
	}
	ctx.walkPostmanItems(items, "", asMap(doc["auth"]))
	if ctx.failure != nil {
		return nil, ctx.failure
	}
	ctx.checkUnresolvedVariables()
	return ctx.plan, nil
}

func postmanVariables(raw []any) []values.KeyValue {
	variables := make([]values.KeyValue, 0, len(raw))
	for _, entry := range raw {
		mapping := asMap(entry)
		name := strings.TrimSpace(asStringValue(mapping["key"]))
		if name == "" {
			name = strings.TrimSpace(asStringValue(mapping["name"]))
		}
		if name == "" {
			continue
		}
		variables = append(variables, values.KeyValue{Name: name, Value: asStringValue(mapping["value"])})
	}
	return variables
}

// walkPostmanItems 递归处理 item：带 item 的是目录，带 request 的是请求。
//
// Postman 的 auth 会沿目录继承，request.auth 为 "inherit" 时继续用上一层的。
func (c *parseContext) walkPostmanItems(items []any, folder string, inheritedAuth map[string]any) {
	for _, raw := range items {
		item := asMap(raw)
		if item == nil {
			continue
		}
		if children := asSlice(item["item"]); children != nil {
			name := collapseSpaces(asString(item["name"]))
			if name == "" {
				name = "Folder"
			}
			next := joinFolder(folder, name)
			if folderDepth(next) > MaxFolderDepth {
				c.fail("The folder depth exceeds %d: %s", MaxFolderDepth, next)
				return
			}
			c.addFolder(next)
			if len(asSlice(item["variable"])) > 0 {
				c.warn("folderVariablesIgnored", next, "")
			}
			auth := inheritedAuth
			if own := asMap(item["auth"]); own != nil && strings.ToLower(asString(own["type"])) != "inherit" {
				auth = own
			}
			c.walkPostmanItems(children, next, auth)
			continue
		}

		rawRequest, present := item["request"]
		if !present {
			continue
		}
		request := c.buildPostmanRequest(item, rawRequest, inheritedAuth)
		if request == nil {
			continue
		}
		request.Folder = c.addFolder(folder)
		c.addRequest(*request)
	}
}

func (c *parseContext) buildPostmanRequest(item map[string]any, rawRequest any, inheritedAuth map[string]any) *values.PlannedRequest {
	http := &values.HTTPRequest{Method: "GET", BodyType: "none"}
	var request map[string]any
	if text, ok := rawRequest.(string); ok {
		// 简写形式：request 直接是 URL 字符串，方法按 GET 处理。
		request = map[string]any{"url": text, "method": "GET"}
	} else {
		request = asMap(rawRequest)
	}
	if method := strings.ToUpper(strings.TrimSpace(asString(request["method"]))); method != "" {
		http.Method = method
	}

	http.URL, http.Params = postmanURL(request["url"])
	if strings.TrimSpace(http.URL) == "" {
		c.skip("invalidUrl", collapseSpaces(asString(item["name"])), "")
		return nil
	}

	headers, headerNotice := postmanHeaders(request["header"])
	if headerNotice != "" {
		c.warn("unsupportedHeaders", collapseSpaces(asString(item["name"])), headerNotice)
	}
	http.Headers = headers

	c.applyPostmanBody(request["body"], http, collapseSpaces(asString(item["name"])))

	auth := inheritedAuth
	if own := asMap(request["auth"]); own != nil && strings.ToLower(asString(own["type"])) != "inherit" {
		auth = own
	}
	applyPostmanAuth(http, auth, c, collapseSpaces(asString(item["name"])))

	name := collapseSpaces(asString(item["name"]))
	if name == "" {
		name = requestDisplayName("", "", http.Method, http.URL)
	}
	return &values.PlannedRequest{
		Name:     truncateRunes(name, 120),
		Protocol: "http",
		HTTP:     http,
	}
}

// postmanURL 解析 url 字段（字符串或结构化对象）。
//
// 结构化对象里 raw 与 query 描述的是同一段地址：有 query 行时把 raw 里的
// `?...` 去掉，否则查询参数会重复两次。
func postmanURL(value any) (string, []values.KeyValue) {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed), nil
	case map[string]any:
		raw := strings.TrimSpace(asString(typed["raw"]))
		rows := make([]values.KeyValue, 0, 4)
		for _, entry := range asSlice(typed["query"]) {
			query := asMap(entry)
			if query == nil || asBool(query["disabled"]) {
				continue
			}
			name := strings.TrimSpace(asStringValue(query["key"]))
			if name == "" {
				continue
			}
			rows = append(rows, values.KeyValue{Name: name, Value: asStringValue(query["value"])})
		}
		if raw == "" {
			raw = composePostmanURL(typed)
		}
		if len(rows) > 0 {
			if index := strings.Index(raw, "?"); index >= 0 {
				raw = raw[:index]
			}
		}
		return raw, rows
	}
	return "", nil
}

// composePostmanURL 在 raw 缺失时按 protocol / host / port / path 还原地址。
func composePostmanURL(url map[string]any) string {
	scheme := strings.TrimSpace(asString(url["protocol"]))
	host := postmanSegments(url["host"], ".")
	path := postmanSegments(url["path"], "/")
	port := strings.TrimSpace(asString(url["port"]))
	if scheme == "" {
		scheme = "https"
	}
	if host == "" {
		return ""
	}
	base := scheme + "://" + host
	if port != "" {
		base += ":" + port
	}
	if path == "" {
		return base + "/"
	}
	return base + "/" + path
}

// postmanSegments 处理 host/path 既可能是数组也可能是字符串的两种写法。
func postmanSegments(value any, separator string) string {
	if text := asString(value); text != "" {
		return strings.Trim(text, separator)
	}
	parts := asSlice(value)
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if text := asStringValue(part); text != "" {
			segments = append(segments, text)
		}
	}
	return strings.Join(segments, separator)
}

// postmanHeaders 解析 header 字段（数组，或一份 `Name: value` 文本）。
func postmanHeaders(value any) ([]values.KeyValue, string) {
	headers := make([]values.KeyValue, 0, 4)
	switch typed := value.(type) {
	case []any:
		for _, entry := range typed {
			header := asMap(entry)
			if header == nil || asBool(header["disabled"]) {
				continue
			}
			name := strings.TrimSpace(asStringValue(header["key"]))
			if name == "" {
				continue
			}
			headers = append(headers, values.KeyValue{Name: name, Value: asStringValue(header["value"])})
		}
		return headers, ""
	case string:
		for _, line := range strings.Split(typed, "\n") {
			line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
			if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
				continue
			}
			name, text, found := strings.Cut(line, ":")
			if !found {
				continue
			}
			headers = append(headers, values.KeyValue{Name: strings.TrimSpace(name), Value: strings.TrimSpace(text)})
		}
		return headers, ""
	}
	return headers, ""
}

func (c *parseContext) applyPostmanBody(value any, http *values.HTTPRequest, where string) {
	body := asMap(value)
	if body == nil {
		return
	}
	switch strings.ToLower(asString(body["mode"])) {
	case "", "none":
		return
	case "raw":
		raw := asString(body["raw"])
		language := strings.ToLower(asString(dig(body, "options", "raw", "language")))
		contentType := strings.ToLower(headerValue(http.Headers, "content-type"))
		switch {
		case language == "json" || isJSONMedia(contentType) || looksLikeJSON(raw):
			http.BodyType = "json"
		case language == "xml" || strings.Contains(contentType, "xml"):
			http.BodyType = "xml"
		default:
			http.BodyType = "text"
		}
		http.BodyText = clampBody(raw)
	case "urlencoded":
		http.BodyType = "form"
		http.FormRows = postmanFormRows(asSlice(body["urlencoded"]), c, where, false)
	case "formdata":
		// formdata 里的文件无法写进快照：文本字段照常导入，文件字段报告后跳过。
		http.BodyType = "form"
		http.FormRows = postmanFormRows(asSlice(body["formdata"]), c, where, true)
		c.warn("multipartDegraded", where, "formdata")
	case "file":
		c.warn("unsupportedBody", where, "file")
	case "graphql":
		c.warn("unsupportedBody", where, "graphql")
	default:
		c.warn("unsupportedBody", where, asString(body["mode"]))
	}
}

func postmanFormRows(entries []any, c *parseContext, where string, detectFiles bool) []values.FormRow {
	rows := make([]values.FormRow, 0, len(entries))
	for _, entry := range entries {
		field := asMap(entry)
		if field == nil || asBool(field["disabled"]) {
			continue
		}
		name := strings.TrimSpace(asStringValue(field["key"]))
		if name == "" {
			continue
		}
		if detectFiles && strings.EqualFold(asString(field["type"]), "file") {
			c.warn("multipartFilesDropped", where, name)
			continue
		}
		rows = append(rows, values.FormRow{Kind: "text", Name: name, Value: asStringValue(field["value"])})
	}
	return rows
}

func looksLikeJSON(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")
}

func headerValue(headers []values.KeyValue, name string) string {
	for _, row := range headers {
		if strings.EqualFold(row.Name, name) {
			return row.Value
		}
	}
	return ""
}

// applyPostmanAuth 把 Postman 的 auth 对象落到请求头或 query 上。
func applyPostmanAuth(http *values.HTTPRequest, auth map[string]any, c *parseContext, where string) {
	if auth == nil {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(asString(auth["type"])))
	switch kind {
	case "", "noauth", "inherit":
		return
	case "bearer":
		token := postmanAuthField(auth, "bearer", "token")
		if !hasHeader(http, "Authorization") {
			http.Headers = append(http.Headers, values.KeyValue{Name: "Authorization", Value: "Bearer " + token})
		}
	case "basic":
		username := postmanAuthField(auth, "basic", "username")
		password := postmanAuthField(auth, "basic", "password")
		value, encoded := basicAuthValue(username, password)
		if !encoded {
			c.warn("authPlaceholder", where, "basic")
		}
		if !hasHeader(http, "Authorization") {
			http.Headers = append(http.Headers, values.KeyValue{Name: "Authorization", Value: value})
		}
	case "apikey":
		key := postmanAuthField(auth, "apikey", "key")
		value := postmanAuthField(auth, "apikey", "value")
		in := strings.ToLower(postmanAuthField(auth, "apikey", "in"))
		if key == "" {
			c.warn("authPlaceholder", where, "apikey")
			return
		}
		if in == "query" {
			ensureQueryParam(http, key, value)
			return
		}
		addHeader(http, key, value)
	default:
		c.warn("unsupportedAuth", where, kind)
	}
}

func postmanAuthField(auth map[string]any, scheme, key string) string {
	for _, entry := range asSlice(auth[scheme]) {
		mapping := asMap(entry)
		if strings.EqualFold(strings.TrimSpace(asString(mapping["key"])), key) {
			return asStringValue(mapping["value"])
		}
	}
	return ""
}

// checkUnresolvedVariables 把 URL / 请求头 / 正文里引用不到的变量报告出来。
//
// 这些请求导入后仍可编辑，但直接发送会被前端的变量检查拦下；提前在预览里说清楚
// 比等到发送时才报错更好。
func (c *parseContext) checkUnresolvedVariables() {
	known := make(map[string]bool, len(c.plan.Variables))
	for _, variable := range c.plan.Variables {
		known[variable.Name] = true
	}
	report := func(where, text string) {
		for _, match := range variableTokenPattern.FindAllStringSubmatch(text, -1) {
			name := strings.TrimSpace(match[1])
			if name == "" || known[name] {
				continue
			}
			c.warn("missingCollectionVariable", where, name)
		}
	}
	for _, request := range c.plan.Requests {
		if request.HTTP == nil {
			continue
		}
		report(request.Name, request.HTTP.URL)
		for _, header := range request.HTTP.Headers {
			report(request.Name, header.Value)
		}
		report(request.Name, request.HTTP.BodyText)
	}
}
