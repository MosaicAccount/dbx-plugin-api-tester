package collection

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// 本文件对应 docs/0.1.4-测试问题与修复任务.md 里的集合相关缺陷：
// 每条测试都尽量复现原 bug 的症状，而不只断言"字段非空"。

// ---------------------------------------------------------------- P0-02

func TestOpenAPIServerVariables(t *testing.T) {
	const template = `
openapi: 3.0.3
info:
  title: Server vars
servers:
  - url: https://{host}/v1
    variables:
      host: %s
paths:
  /pets:
    get:
      summary: List
      responses:
        '200':
          description: ok
`
	cases := []struct {
		name       string
		variable   string
		wantBase   string
		wantWarn   string
		wantNotice bool
	}{
		{name: "没有 default", variable: "{}", wantBase: "https://{host}/v1", wantWarn: "missingServerVariable", wantNotice: true},
		{name: "default 是空串", variable: `{default: ""}`, wantBase: "https://{host}/v1", wantWarn: "missingServerVariable", wantNotice: true},
		{name: "只有 enum", variable: `{enum: [api.example.com]}`, wantBase: "https://api.example.com/v1"},
		{name: "有 default", variable: `{default: api.example.com}`, wantBase: "https://api.example.com/v1"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			plan, failure := Parse(fmt.Sprintf(template, testCase.variable), "server.yaml")
			if failure != nil {
				t.Fatalf("unexpected error: %v", failure)
			}
			if plan.BaseURL != testCase.wantBase {
				t.Fatalf("unexpected base url: %q (want %q)", plan.BaseURL, testCase.wantBase)
			}
			// 关键回归：任何情况下都不能出现 `https:///v1` 这种空 host。
			for _, request := range plan.Requests {
				if strings.Contains(request.HTTP.URL, "https:///") {
					t.Fatalf("empty host leaked into the request url: %q", request.HTTP.URL)
				}
			}
			if testCase.wantNotice && !hasNotice(plan.Warnings, testCase.wantWarn, "") {
				t.Fatalf("missing %q warning: %+v", testCase.wantWarn, plan.Warnings)
			}
			if !testCase.wantNotice && hasNotice(plan.Warnings, "missingServerVariable", "") {
				t.Fatalf("unexpected server-variable warning: %+v", plan.Warnings)
			}
		})
	}
}

func TestOpenAPIRelativeServerWarns(t *testing.T) {
	const document = `
openapi: 3.0.3
info:
  title: Relative
servers:
  - url: /api
paths:
  /pets:
    get:
      summary: List
      responses:
        '200':
          description: ok
`
	plan, failure := Parse(document, "relative.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if !hasNotice(plan.Warnings, "missingServer", "/api") {
		t.Fatalf("relative server must warn: %+v", plan.Warnings)
	}
	if plan.Requests[0].HTTP.URL != "/api/pets" {
		t.Fatalf("unexpected url: %q", plan.Requests[0].HTTP.URL)
	}
}

func TestSwaggerBasePathOnlyWarns(t *testing.T) {
	const document = `
swagger: "2.0"
info:
  title: No host
basePath: /v2
paths:
  /pets:
    get:
      summary: List
      responses:
        '200':
          description: ok
`
	plan, failure := Parse(document, "nohost.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if !hasNotice(plan.Warnings, "missingServer", "/v2") {
		t.Fatalf("basePath without host must warn: %+v", plan.Warnings)
	}
}

// ---------------------------------------------------------------- P0-03

func TestPostmanRootRequestsStayAtRoot(t *testing.T) {
	items := []values.ExportItem{
		{
			Name:     "root request",
			Folder:   "",
			Protocol: "http",
			HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/root"},
		},
		{
			Name:     "folder request",
			Folder:   "Folder",
			Protocol: "http",
			HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/folder"},
		},
		{
			Name:     "nested request",
			Folder:   "Nested/Child",
			Protocol: "http",
			HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/nested"},
		},
	}
	result, failure := Build(values.ExportParams{Target: "postman", Title: "Root", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}

	var document map[string]any
	if err := json.Unmarshal([]byte(result.Content), &document); err != nil {
		t.Fatalf("cannot decode the exported collection: %v", err)
	}
	// 导出物里不能出现 name 为空的目录。
	for _, raw := range asSlice(document["item"]) {
		entry := asMap(raw)
		if _, isFolder := entry["item"]; isFolder && strings.TrimSpace(asString(entry["name"])) == "" {
			t.Fatalf("nameless folder must not be created: %+v", entry)
		}
	}

	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	byName := map[string]string{}
	for _, request := range plan.Requests {
		byName[request.Name] = request.Folder
	}
	if byName["root request"] != "" {
		t.Fatalf("root request moved into a folder: %q", byName["root request"])
	}
	if byName["folder request"] != "Folder" {
		t.Fatalf("unexpected folder: %q", byName["folder request"])
	}
	if byName["nested request"] != "Nested/Child" {
		t.Fatalf("unexpected folder: %q", byName["nested request"])
	}
}

// ---------------------------------------------------------------- P0-04

func TestOpenAPIMultiServerRoundTrip(t *testing.T) {
	items := []values.ExportItem{
		{
			Name:     "one",
			Protocol: "http",
			HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://one.test/v1/users"},
		},
		{
			Name:     "two",
			Protocol: "http",
			HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://two.test/v1/items"},
		},
	}
	result, failure := Build(values.ExportParams{Target: "openapi3", Title: "Multi", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	got := map[string]string{}
	for _, request := range plan.Requests {
		got[request.Name] = request.HTTP.URL
	}
	if got["one"] != "https://one.test/v1/users" {
		t.Fatalf("first host changed: %q", got["one"])
	}
	// 原 bug：这里会变成 https://one.test/v1/items。
	if got["two"] != "https://two.test/v1/items" {
		t.Fatalf("cross-host request was rewritten: %q", got["two"])
	}
}

// ---------------------------------------------------------------- P0-05

func TestSwagger2BodyExampleRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		body string
		want any
	}{
		{name: "对象", body: `{"name":"Tom","n":1,"ok":true}`, want: map[string]any{"name": "Tom", "n": float64(1), "ok": true}},
		{name: "数组", body: `[1,"two",false]`, want: []any{float64(1), "two", false}},
		{name: "数字", body: `42`, want: float64(42)},
		{name: "布尔", body: `true`, want: true},
		{name: "字符串", body: `"plain"`, want: "plain"},
		{name: "null", body: `null`, want: nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			items := []values.ExportItem{{
				Name:     "Body",
				Protocol: "http",
				HTTP: &values.HTTPRequest{
					Method:   "POST",
					URL:      "https://api.example.com/things",
					BodyType: "json",
					BodyText: testCase.body,
				},
			}}
			result, failure := Build(values.ExportParams{Target: "swagger2", Title: "Body", Items: items})
			if failure != nil {
				t.Fatalf("unexpected error: %v", failure)
			}
			plan, parseFailure := Parse(result.Content, result.FileName)
			if parseFailure != nil {
				t.Fatalf("unexpected parse error: %v", parseFailure)
			}
			request := plan.Requests[0].HTTP
			if request.BodyType != "json" {
				t.Fatalf("unexpected body type: %q", request.BodyType)
			}
			var got any
			if err := json.Unmarshal([]byte(request.BodyText), &got); err != nil {
				t.Fatalf("round-trip body is not JSON: %q (%v)", request.BodyText, err)
			}
			if !jsonEqual(got, testCase.want) {
				t.Fatalf("value changed: got %#v want %#v", got, testCase.want)
			}
		})
	}
}

// ---------------------------------------------------------------- P0-06

func TestVariablesExtensionRoundTrip(t *testing.T) {
	items := []values.ExportItem{{
		Name:     "Templated",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "{{baseUrl}}/users"},
	}}
	variables := []values.ExportVariable{
		{Name: "baseUrl", Value: "https://api.example.com"},
		{Name: "token", Value: "secret", Secret: true},
	}
	for _, target := range []string{"openapi3", "swagger2"} {
		for _, syntax := range []string{"json", "yaml"} {
			name := target + "/" + syntax
			t.Run(name, func(t *testing.T) {
				result, failure := Build(values.ExportParams{
					Target: target, Syntax: syntax, Title: "Vars", Items: items, Variables: variables,
				})
				if failure != nil {
					t.Fatalf("unexpected error: %v", failure)
				}
				plan, parseFailure := Parse(result.Content, result.FileName)
				if parseFailure != nil {
					t.Fatalf("unexpected parse error: %v", parseFailure)
				}
				if plan.Requests[0].HTTP.URL != "{{baseUrl}}/users" {
					t.Fatalf("templated url changed: %q", plan.Requests[0].HTTP.URL)
				}
				got := importVariablesByName(plan.Variables)
				if got["baseUrl"] != "https://api.example.com" {
					t.Fatalf("variable was not restored: %+v", plan.Variables)
				}
				if _, leaked := got["token"]; leaked {
					t.Fatalf("secret variable leaked into the import plan: %+v", plan.Variables)
				}
			})
		}
	}
}

// ---------------------------------------------------------------- P1-04

func TestPostmanRawQueryIsMerged(t *testing.T) {
	document := `{
	  "info": {"name": "Query", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
	  "item": [{
	    "name": "three-in-raw",
	    "request": {
	      "method": "GET",
	      "url": {
	        "raw": "https://api.example.com/search?a=1&b=2&c=3",
	        "query": [{"key": "a", "value": "9"}]
	      }
	    }
	  }]
	}`
	plan, failure := Parse(document, "query.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	request := plan.Requests[0].HTTP
	if request.URL != "https://api.example.com/search" {
		t.Fatalf("unexpected base url: %q", request.URL)
	}
	got := map[string]string{}
	for _, row := range request.Params {
		got[row.Name] = row.Value
	}
	// 原 bug：raw 里的 b / c 被整段截断丢掉。
	if len(request.Params) != 3 {
		t.Fatalf("query parameters were lost: %+v", request.Params)
	}
	if got["a"] != "9" || got["b"] != "2" || got["c"] != "3" {
		t.Fatalf("unexpected merged query: %+v", got)
	}
}

func TestPostmanRawQueryWithoutStructured(t *testing.T) {
	document := `{
	  "info": {"name": "Query", "schema": "v2.1.0"},
	  "item": [{"name": "raw-only", "request": {"method": "GET", "url": "https://api.example.com/search?a=1&b=2"}}]
	}`
	plan, failure := Parse(document, "query.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	// 字符串形式保持原样（查询串留在 URL 里），不丢参数。
	if plan.Requests[0].HTTP.URL != "https://api.example.com/search?a=1&b=2" {
		t.Fatalf("unexpected url: %q", plan.Requests[0].HTTP.URL)
	}
}

// ---------------------------------------------------------------- P1-05

func TestPostmanPathVariableReplacement(t *testing.T) {
	document := `{
	  "info": {"name": "Paths", "schema": "v2.1.0"},
	  "item": [{
	    "name": "get-user",
	    "request": {
	      "method": "GET",
	      "url": {
	        "raw": "https://api.example.com/users/:id",
	        "protocol": "https",
	        "host": ["api", "example", "com"],
	        "path": ["users", ":id"],
	        "variable": [{"key": "id", "value": "42"}]
	      }
	    }
	  }]
	}`
	plan, failure := Parse(document, "path.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	// 原 bug：字面量 `:id` 被当成路径发出去。
	if plan.Requests[0].HTTP.URL != "https://api.example.com/users/42" {
		t.Fatalf("path variable was not replaced: %q", plan.Requests[0].HTTP.URL)
	}
}

func TestPostmanPathVariableWithoutValueWarns(t *testing.T) {
	document := `{
	  "info": {"name": "Paths", "schema": "v2.1.0"},
	  "item": [{
	    "name": "get-user",
	    "request": {
	      "method": "GET",
	      "url": {
	        "raw": "https://api.example.com/users/:id/posts/:postId",
	        "variable": [{"key": "id", "value": ""}]
	      }
	    }
	  }]
	}`
	plan, failure := Parse(document, "path.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if !strings.Contains(plan.Requests[0].HTTP.URL, ":id") {
		t.Fatalf("a missing path variable must stay in place: %q", plan.Requests[0].HTTP.URL)
	}
	if !hasNotice(plan.Warnings, "missingPathVariable", "id") {
		t.Fatalf("missing path variable must warn: %+v", plan.Warnings)
	}
	if !hasNotice(plan.Warnings, "missingPathVariable", "postId") {
		t.Fatalf("undeclared path variable must warn: %+v", plan.Warnings)
	}
}

func TestPostmanPortIsNotAPathVariable(t *testing.T) {
	document := `{
	  "info": {"name": "Port", "schema": "v2.1.0"},
	  "item": [{"name": "local", "request": {"method": "GET", "url": "http://127.0.0.1:8080/health"}}]
	}`
	plan, failure := Parse(document, "port.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if hasNotice(plan.Warnings, "missingPathVariable", "8080") {
		t.Fatalf("the port must not be treated as a path variable: %+v", plan.Warnings)
	}
}

// ---------------------------------------------------------------- P1-07

func TestOpenAPIXMLBody(t *testing.T) {
	const document = `
openapi: 3.0.3
info:
  title: XML
paths:
  /pets:
    post:
      summary: Create
      requestBody:
        content:
          application/xml:
            schema:
              type: object
              properties:
                name:
                  type: string
                tags:
                  type: array
                  items:
                    type: string
      responses:
        '200':
          description: ok
`
	plan, failure := Parse(document, "xml.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	request := plan.Requests[0].HTTP
	if request.BodyType != "xml" {
		t.Fatalf("unexpected body type: %q", request.BodyType)
	}
	// 原 bug：XML 被生成为 JSON 文本。
	if !strings.HasPrefix(strings.TrimSpace(request.BodyText), "<root>") {
		t.Fatalf("body is not XML: %q", request.BodyText)
	}
	if !strings.Contains(request.BodyText, "<name>string</name>") {
		t.Fatalf("object properties were not converted: %q", request.BodyText)
	}
	if !strings.Contains(request.BodyText, "<tags><item>string</item></tags>") {
		t.Fatalf("array items were not converted: %q", request.BodyText)
	}
	if !strings.HasSuffix(strings.TrimSpace(request.BodyText), "</root>") {
		t.Fatalf("body is not closed: %q", request.BodyText)
	}
}

// ---------------------------------------------------------------- P1-08

func TestTemplatedURLRoundTrip(t *testing.T) {
	cases := []string{
		"{{baseUrl}}",
		"{{baseUrl}}/x",
		"https://{{host}}/x",
		"http://{{host}}:{{port}}/x",
		"{{scheme}}://{{host}}/x",
	}
	for _, rawURL := range cases {
		t.Run(rawURL, func(t *testing.T) {
			items := []values.ExportItem{{
				Name:     "Templated",
				Protocol: "http",
				HTTP:     &values.HTTPRequest{Method: "GET", URL: rawURL},
			}}
			for _, target := range []string{"openapi3", "swagger2"} {
				result, failure := Build(values.ExportParams{Target: target, Title: "Templated", Items: items})
				if failure != nil {
					t.Fatalf("%s: unexpected error: %v", target, failure)
				}
				if result.Exported != 1 {
					t.Fatalf("%s: template url was skipped: %+v", target, result.Skipped)
				}
				plan, parseFailure := Parse(result.Content, result.FileName)
				if parseFailure != nil {
					t.Fatalf("%s: unexpected parse error: %v", target, parseFailure)
				}
				if plan.Requests[0].HTTP.URL != rawURL {
					t.Fatalf("%s: round-trip url changed: %q", target, plan.Requests[0].HTTP.URL)
				}
			}
		})
	}
}

// ---------------------------------------------------------------- P1-09

func TestEncodedPathIsPreserved(t *testing.T) {
	rawURL := "https://api.example.com/a%2Fb%3Fc%23d%20e/%E4%B8%AD"
	items := []values.ExportItem{{
		Name:     "Encoded",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: rawURL},
	}}
	result, failure := Build(values.ExportParams{Target: "openapi3", Title: "Encoded", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(result.Content), &document); err != nil {
		t.Fatalf("cannot decode document: %v", err)
	}
	paths := asMap(document["paths"])
	if _, ok := paths["/a%2Fb%3Fc%23d%20e/%E4%B8%AD"]; !ok {
		t.Fatalf("encoded path was decoded: %v", keysOfAny(paths))
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	if plan.Requests[0].HTTP.URL != rawURL {
		t.Fatalf("encoded path changed: %q", plan.Requests[0].HTTP.URL)
	}
}

// ---------------------------------------------------------------- P1-10

func TestOpenAPIPathParameterIsEscaped(t *testing.T) {
	const document = `
openapi: 3.0.3
info:
  title: Escaping
paths:
  /files/{name}:
    get:
      summary: Read
      parameters:
        - name: name
          in: path
          required: true
          schema:
            type: string
          example: "a/b?c#d"
      responses:
        '200':
          description: ok
`
	plan, failure := Parse(document, "escape.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	got := plan.Requests[0].HTTP.URL
	// 原 bug：示例值里的 `/`、`?`、`#` 把路径拆成了不同的结构。
	if !strings.HasSuffix(got, "/files/a%2Fb%3Fc%23d") {
		t.Fatalf("path parameter was not escaped: %q", got)
	}
}

func TestExportedPathParametersAreDeclared(t *testing.T) {
	items := []values.ExportItem{{
		Name:     "Get user",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/users/{id}/posts/{postId}"},
	}}
	for _, target := range []string{"openapi3", "swagger2"} {
		result, failure := Build(values.ExportParams{Target: target, Title: "Paths", Items: items})
		if failure != nil {
			t.Fatalf("%s: unexpected error: %v", target, failure)
		}
		var document map[string]any
		if err := json.Unmarshal([]byte(result.Content), &document); err != nil {
			t.Fatalf("%s: cannot decode document: %v", target, err)
		}
		operation := asMap(asMap(asMap(document["paths"])["/users/{id}/posts/{postId}"])["get"])
		declared := map[string]bool{}
		for _, raw := range asSlice(operation["parameters"]) {
			param := asMap(raw)
			if asString(param["in"]) == "path" && asBool(param["required"]) {
				declared[asString(param["name"])] = true
			}
		}
		if !declared["id"] || !declared["postId"] {
			t.Fatalf("%s: path parameters were not declared: %+v", target, operation["parameters"])
		}
	}
}

// ---------------------------------------------------------------- P1-11

func TestMediaTypeWithParameters(t *testing.T) {
	const document = `
openapi: 3.0.3
info:
  title: Charset
paths:
  /pets:
    post:
      summary: Create
      requestBody:
        content:
          application/json; charset=utf-8:
            schema:
              type: object
              properties:
                name:
                  type: string
      responses:
        '200':
          description: ok
`
	plan, failure := Parse(document, "charset.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	request := plan.Requests[0].HTTP
	// 原 bug：带参数的 media type 不被识别，bodyType 变成 none。
	if request.BodyType != "json" {
		t.Fatalf("media type parameters broke detection: %q", request.BodyType)
	}
	if !strings.Contains(request.BodyText, `"name"`) {
		t.Fatalf("body was dropped: %q", request.BodyText)
	}
}

func TestSwaggerConsumesWithParameters(t *testing.T) {
	const document = `
swagger: "2.0"
info:
  title: Charset
consumes:
  - application/json;charset=UTF-8
paths:
  /pets:
    post:
      summary: Create
      parameters:
        - name: body
          in: body
          schema:
            type: object
            properties:
              name:
                type: string
      responses:
        '200':
          description: ok
`
	plan, failure := Parse(document, "consumes.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Requests[0].HTTP.BodyType != "json" {
		t.Fatalf("consumes parameters broke detection: %q", plan.Requests[0].HTTP.BodyType)
	}
}

func TestPostmanContentTypeWithParameters(t *testing.T) {
	document := `{
	  "info": {"name": "Charset", "schema": "v2.1.0"},
	  "item": [{
	    "name": "raw-json",
	    "request": {
	      "method": "POST",
	      "url": "https://api.example.com/pets",
	      "header": [{"key": "Content-Type", "value": "application/json; charset=utf-8"}],
	      "body": {"mode": "raw", "raw": "{\"name\":\"Tom\"}"}
	    }
	  }]
	}`
	plan, failure := Parse(document, "charset.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Requests[0].HTTP.BodyType != "json" {
		t.Fatalf("content-type parameters broke detection: %q", plan.Requests[0].HTTP.BodyType)
	}
}

// ---------------------------------------------------------------- P1-12

func TestSwaggerBodyAndFormData(t *testing.T) {
	const base = `
swagger: "2.0"
info:
  title: Forms
paths:
  /submit:
    post:
      summary: Submit
      %s
      parameters:
        %s
      responses:
        '200':
          description: ok
`
	bodyParam := `- name: body
          in: body
          schema:
            type: object
            properties:
              name:
                type: string`
	formParam := `- name: note
          in: formData
          type: string`
	bodyOnly := fmt.Sprintf(base, `consumes: [application/json]`, bodyParam)
	formOnly := fmt.Sprintf(base, `consumes: [application/x-www-form-urlencoded]`, formParam)
	both := fmt.Sprintf(base, `consumes: [application/x-www-form-urlencoded]`, bodyParam+"\n        "+formParam)

	t.Run("body only", func(t *testing.T) {
		plan, failure := Parse(bodyOnly, "body.yaml")
		if failure != nil {
			t.Fatalf("unexpected error: %v", failure)
		}
		if plan.Requests[0].HTTP.BodyType != "json" {
			t.Fatalf("unexpected body type: %q", plan.Requests[0].HTTP.BodyType)
		}
	})
	t.Run("formData only", func(t *testing.T) {
		plan, failure := Parse(formOnly, "form.yaml")
		if failure != nil {
			t.Fatalf("unexpected error: %v", failure)
		}
		if plan.Requests[0].HTTP.BodyType != "form" {
			t.Fatalf("unexpected body type: %q", plan.Requests[0].HTTP.BodyType)
		}
	})
	t.Run("body and formData", func(t *testing.T) {
		plan, failure := Parse(both, "both.yaml")
		if failure != nil {
			t.Fatalf("unexpected error: %v", failure)
		}
		http := plan.Requests[0].HTTP
		// 原 bug：schema 生成的 JSON 残留在 bodyText 里，被当成表单正文发出去。
		if http.BodyType != "form" || strings.TrimSpace(http.BodyText) != "" {
			t.Fatalf("form request kept a JSON body: type=%q text=%q", http.BodyType, http.BodyText)
		}
		if len(http.FormRows) != 1 || http.FormRows[0].Name != "note" {
			t.Fatalf("form fields were lost: %+v", http.FormRows)
		}
		if !hasNotice(plan.Warnings, "bodyIgnored", "body") {
			t.Fatalf("the ignored body parameter must be reported: %+v", plan.Warnings)
		}
	})
}

// ---------------------------------------------------------------- P2-04

func TestAllOfIsMerged(t *testing.T) {
	const document = `
openapi: 3.0.3
info:
  title: AllOf
components:
  schemas:
    Base:
      type: object
      properties:
        id:
          type: string
paths:
  /pets:
    post:
      summary: Create
      requestBody:
        content:
          application/json:
            schema:
              allOf:
                - $ref: '#/components/schemas/Base'
                - type: object
                  properties:
                    name:
                      type: string
      responses:
        '200':
          description: ok
`
	plan, failure := Parse(document, "allof.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	body := plan.Requests[0].HTTP.BodyText
	// 原 bug：只取首个分支，name 字段缺失。
	if !strings.Contains(body, `"id"`) || !strings.Contains(body, `"name"`) {
		t.Fatalf("allOf branches were not merged: %q", body)
	}
}

func TestExternalRefIsReported(t *testing.T) {
	const document = `
openapi: 3.0.3
info:
  title: External
paths:
  /pets:
    post:
      summary: Create
      requestBody:
        content:
          application/json:
            schema:
              $ref: 'common.yaml#/components/schemas/Pet'
      responses:
        '200':
          description: ok
`
	plan, failure := Parse(document, "external.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	// 原 bug：外部 $ref 静默消失，用户只看到空 body。
	if !hasNotice(plan.Skipped, "externalRef", "common.yaml#/components/schemas/Pet") {
		t.Fatalf("external ref must be reported: %+v", plan.Skipped)
	}
}

// ---------------------------------------------------------------- P2-05

func TestYAMLVersionForms(t *testing.T) {
	document := func(version string) string {
		return "openapi: " + version + `
info:
  title: Version
paths:
  /pets:
    get:
      summary: List
      responses:
        '200':
          description: ok
`
	}
	// 原 bug：未加引号的 `3.0` 被 YAML 读成 float，字符串前缀判断失败。
	for _, version := range []string{"3", "3.0", "3.0.0", `"3.0"`} {
		plan, failure := Parse(document(version), "version.yaml")
		if failure != nil {
			t.Fatalf("openapi %s was rejected: %v", version, failure)
		}
		if plan.Format != "openapi3" {
			t.Fatalf("openapi %s detected as %q", version, plan.Format)
		}
	}
}

// ---------------------------------------------------------------- P2-06 / P2-07 / P2-08

func TestPostmanMultipartExportKeepsFormData(t *testing.T) {
	items := []values.ExportItem{{
		Name:     "Upload",
		Protocol: "http",
		HTTP: &values.HTTPRequest{
			Method:   "POST",
			URL:      "https://api.example.com/upload",
			BodyType: "multipart",
			FormRows: []values.FormRow{{Kind: "text", Name: "note", Value: "hi"}},
		},
	}}
	result, failure := Build(values.ExportParams{Target: "postman", Title: "Upload", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if !strings.Contains(result.Content, "\"mode\": \"formdata\"") {
		t.Fatalf("multipart should be written as formdata: %s", result.Content)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	// 往返后编码保持 multipart；文件内容进不了 JSON，导入时提示补选。
	if plan.Requests[0].HTTP.BodyType != "multipart" {
		t.Fatalf("unexpected round-trip body type: %q", plan.Requests[0].HTTP.BodyType)
	}
}

func TestPostmanVariablesKeepDisabledAndSecret(t *testing.T) {
	document := `{
	  "info": {"name": "Vars", "schema": "v2.1.0"},
	  "variable": [
	    {"key": "baseUrl", "value": "https://api.example.com"},
	    {"key": "legacy", "value": "old", "disabled": true},
	    {"key": "token", "value": "s3cret", "type": "secret"}
	  ],
	  "item": [{"name": "List", "request": {"method": "GET", "url": "{{baseUrl}}/users"}}]
	}`
	plan, failure := Parse(document, "vars.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	byName := map[string]values.ImportVariable{}
	for _, variable := range plan.Variables {
		byName[variable.Name] = variable
	}
	// 原 bug：disabled / secret 标记在这一层就丢了，前端无从还原。
	if !byName["legacy"].Disabled {
		t.Fatalf("disabled variable was re-enabled: %+v", byName["legacy"])
	}
	if !byName["token"].Secret {
		t.Fatalf("secret variable lost its marker: %+v", byName["token"])
	}
	if byName["baseUrl"].Disabled || byName["baseUrl"].Secret {
		t.Fatalf("plain variable was mis-marked: %+v", byName["baseUrl"])
	}
}

func TestSecretVariablesAreCounted(t *testing.T) {
	items := []values.ExportItem{{
		Name:     "One",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/users"},
	}}
	variables := []values.ExportVariable{
		{Name: "baseUrl", Value: "https://api.example.com"},
		{Name: "token", Value: "secret", Secret: true},
	}
	for _, target := range []string{"openapi3", "swagger2", "postman"} {
		result, failure := Build(values.ExportParams{Target: target, Title: "Secrets", Items: items, Variables: variables})
		if failure != nil {
			t.Fatalf("%s: unexpected error: %v", target, failure)
		}
		// 原 bug：secret 变量被跳过却没有任何计数，用户不知道少了东西。
		if result.SecretsOmitted != 1 {
			t.Fatalf("%s: secretsOmitted = %d (want 1)", target, result.SecretsOmitted)
		}
	}
}

// ---------------------------------------------------------------- 断言辅助

func importVariablesByName(variables []values.ImportVariable) map[string]string {
	out := make(map[string]string, len(variables))
	for _, variable := range variables {
		out[variable.Name] = variable.Value
	}
	return out
}

func keysOfAny(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	return keys
}

func jsonEqual(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return string(leftJSON) == string(rightJSON)
}

// ---------------------------------------------------------------- 回归 fixture

// 这份样例来自真实导出：中文 schema 名、percent-encoded 的 $ref、multipart 文件字段。
// 只保留两条接口并换掉 host，用来防止"编码引用解析不了"和"multipart 降级"回归。
func TestEncodedRefFixtureImports(t *testing.T) {
	raw, err := os.ReadFile("testdata/encoded-refs.openapi.json")
	if err != nil {
		t.Fatalf("cannot read fixture: %v", err)
	}
	plan, failure := Parse(string(raw), "encoded-refs.openapi.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Format != "openapi3" {
		t.Fatalf("unexpected format: %q", plan.Format)
	}
	if len(plan.Requests) != 2 {
		t.Fatalf("unexpected request count: %d", len(plan.Requests))
	}
	if len(plan.Skipped) != 0 {
		t.Fatalf("encoded refs should resolve: %+v", plan.Skipped)
	}

	byName := map[string]values.PlannedRequest{}
	for _, request := range plan.Requests {
		byName[request.Name] = request
	}

	save, ok := byName["保存检查内容"]
	if !ok {
		t.Fatalf("missing request: %v", keysOf(byName))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(save.HTTP.BodyText), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	data, ok := body["dataJson"].(map[string]any)
	if !ok {
		t.Fatalf("encoded $ref was not expanded: %#v", body["dataJson"])
	}
	if data["checkInfoCode"] != "string" {
		t.Fatalf("unexpected nested field: %#v", data)
	}
	options, ok := data["options"].([]any)
	if !ok || len(options) != 1 {
		t.Fatalf("nested array ref was not expanded: %#v", data["options"])
	}
	option, _ := options[0].(map[string]any)
	if option["radio"] != "string" {
		t.Fatalf("unexpected nested option: %#v", option)
	}

	upload, ok := byName["按指定存储桶上传文件"]
	if !ok {
		t.Fatalf("missing request: %v", keysOf(byName))
	}
	if upload.HTTP.BodyType != "multipart" {
		t.Fatalf("multipart encoding was lost: %q", upload.HTTP.BodyType)
	}
	if len(upload.HTTP.FormRows) != 1 || upload.HTTP.FormRows[0].Name != "bucket" {
		t.Fatalf("text fields were lost: %+v", upload.HTTP.FormRows)
	}
	if !hasNotice(plan.Warnings, "multipartFilesDropped", "file") {
		t.Fatalf("the binary field must be reported: %+v", plan.Warnings)
	}
}

// 导入 → 导出 OpenAPI → 再导入：请求数、名称、multipart 编码都要稳定。
func TestEncodedRefFixtureRoundTrip(t *testing.T) {
	raw, err := os.ReadFile("testdata/encoded-refs.openapi.json")
	if err != nil {
		t.Fatalf("cannot read fixture: %v", err)
	}
	first, failure := Parse(string(raw), "encoded-refs.openapi.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	items := make([]values.ExportItem, 0, len(first.Requests))
	for _, request := range first.Requests {
		items = append(items, values.ExportItem{
			Name:     request.Name,
			Folder:   request.Folder,
			Protocol: request.Protocol,
			HTTP:     request.HTTP,
		})
	}
	result, buildFailure := Build(values.ExportParams{Target: "openapi3", Title: "Encoded", Items: items})
	if buildFailure != nil {
		t.Fatalf("unexpected build error: %v", buildFailure)
	}
	second, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	if len(second.Requests) != len(first.Requests) {
		t.Fatalf("round-trip lost requests: %d != %d", len(second.Requests), len(first.Requests))
	}
	byName := map[string]values.PlannedRequest{}
	for _, request := range second.Requests {
		byName[request.Name] = request
	}
	save, ok := byName["保存检查内容"]
	if !ok {
		t.Fatalf("round-trip lost the request: %v", keysOf(byName))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(save.HTTP.BodyText), &body); err != nil {
		t.Fatalf("round-trip body is not JSON: %v", err)
	}
	if _, ok := body["dataJson"].(map[string]any); !ok {
		t.Fatalf("round-trip lost the nested object: %#v", body["dataJson"])
	}
	upload := byName["按指定存储桶上传文件"]
	if upload.HTTP.BodyType != "multipart" {
		t.Fatalf("round-trip lost multipart encoding: %q", upload.HTTP.BodyType)
	}
}

// ---------------------------------------------------------------- 3.1 真实样例

// Scalar 的 3.1 示例文档：webhooks + 数值 exclusiveMinimum，保持原样作为回归输入。
func TestOpenAPI31ScalarFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/openapi31-scalar-galaxy.yaml")
	if err != nil {
		t.Fatalf("cannot read fixture: %v", err)
	}
	plan, failure := Parse(string(raw), "openapi31-scalar-galaxy.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Format != "openapi31" {
		t.Fatalf("unexpected format: %q", plan.Format)
	}
	if len(plan.Requests) == 0 {
		t.Fatal("the fixture should import at least one request")
	}
	// webhooks 是服务端回调，不能当请求导入，但必须让用户知道被跳过了。
	if !hasNotice(plan.Warnings, "webhooksIgnored", "") {
		t.Fatalf("webhooks must be reported: %+v", plan.Warnings)
	}
}

func TestOpenAPI31WebhookOnlyIsRejected(t *testing.T) {
	raw, err := os.ReadFile("testdata/openapi31-webhook.yaml")
	if err != nil {
		t.Fatalf("cannot read fixture: %v", err)
	}
	_, failure := Parse(string(raw), "openapi31-webhook.yaml")
	if failure == nil {
		t.Fatal("a webhook-only document should not be imported as requests")
	}
	if !strings.Contains(strings.ToLower(failure.Message), "webhook") {
		t.Fatalf("the error should explain webhooks: %s", failure.Message)
	}
}

func TestOpenAPI31ContentMediaTypeIsFile(t *testing.T) {
	content := `
openapi: 3.1.0
info: {title: Upload, version: 1.0.0}
paths:
  /upload:
    post:
      requestBody:
        content:
          multipart/form-data:
            schema:
              type: object
              properties:
                file: {type: string, contentMediaType: application/octet-stream}
                note: {type: string, examples: [hi]}
      responses:
        '200': {description: ok}
`
	plan, failure := Parse(content, "upload.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	http := plan.Requests[0].HTTP
	if http.BodyType != "multipart" {
		t.Fatalf("multipart encoding was lost: %q", http.BodyType)
	}
	if len(http.FormRows) != 1 || http.FormRows[0].Name != "note" {
		t.Fatalf("text field was lost: %+v", http.FormRows)
	}
	if !hasNotice(plan.Warnings, "multipartFilesDropped", "file") {
		t.Fatalf("contentMediaType binary should be treated as a file: %+v", plan.Warnings)
	}
}
