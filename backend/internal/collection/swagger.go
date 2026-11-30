package collection

import (
	"strings"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// Swagger 2.0 解析：尽量把 2.0 的结构（host/basePath、body/formData 参数、
// securityDefinitions）翻译成和 OpenAPI 3.x 相同的中间形态，映射阶段复用
// apiParameter、applyParameters、applySecurity、sample 这些共用助手。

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
// Swagger 2.0
// ---------------------------------------------------------------------------

func parseSwagger(doc map[string]any) (*values.ImportPlan, *apperr.Error) {
	ctx := newParseContext("swagger2", collectionTitle(doc, "Swagger"))
	reportExternalRefs(ctx, doc)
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
