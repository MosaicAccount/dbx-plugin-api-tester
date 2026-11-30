package collection

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// 这些测试只覆盖"文件 → 导入计划 / 导出文档"的纯函数，不涉及宿主存储。

const openAPIYAML = `
openapi: 3.0.3
info:
  title: Pet API
servers:
  - url: https://api.example.com/v1
components:
  parameters:
    PageParam:
      name: page
      in: query
      schema:
        type: integer
      example: 7
  requestBodies:
    PetBody:
      content:
        application/json:
          schema:
            type: object
            properties:
              name:
                type: string
                example: Rex
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
paths:
  /pets:
    get:
      operationId: listPets
      summary: List pets
      tags: [Pets]
      security:
        - bearerAuth: []
      parameters:
        - $ref: '#/components/parameters/PageParam'
      responses:
        '200':
          description: ok
    post:
      summary: Create pet
      tags: [Pets]
      requestBody:
        $ref: '#/components/requestBodies/PetBody'
      responses:
        '201':
          description: created
  /pets/{petId}:
    get:
      summary: Get pet
      tags: [Pets]
      parameters:
        - name: petId
          in: path
          required: true
          schema:
            type: string
          example: '42'
      responses:
        '200':
          description: ok
`

func TestParseOpenAPIYAML(t *testing.T) {
	plan, failure := Parse(openAPIYAML, "pet.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Format != "openapi3" || plan.Title != "Pet API" {
		t.Fatalf("unexpected header: %+v", plan)
	}
	if plan.BaseURL != "https://api.example.com/v1" {
		t.Fatalf("unexpected base url: %q", plan.BaseURL)
	}
	if len(plan.Requests) != 3 {
		t.Fatalf("expected 3 operations, got %d", len(plan.Requests))
	}
	if len(plan.Folders) != 1 || plan.Folders[0] != "Pets" {
		t.Fatalf("unexpected folders: %v", plan.Folders)
	}

	byName := map[string]values.PlannedRequest{}
	for _, request := range plan.Requests {
		byName[request.Name] = request
	}
	list, ok := byName["List pets"]
	if !ok {
		t.Fatalf("missing operation, got names %v", keysOf(byName))
	}
	if list.HTTP.Method != "GET" || list.HTTP.URL != "https://api.example.com/v1/pets" {
		t.Fatalf("unexpected list request: %+v", list.HTTP)
	}
	// $ref 参数解析出示例值，并放进 query。
	if len(list.HTTP.Params) != 1 || list.HTTP.Params[0].Name != "page" || list.HTTP.Params[0].Value != "7" {
		t.Fatalf("unexpected params: %+v", list.HTTP.Params)
	}
	// bearer 安全方案落到 Authorization，值留空由用户填。
	if headerValueOf(list.HTTP.Headers, "Authorization") != "Bearer " {
		t.Fatalf("unexpected auth header: %+v", list.HTTP.Headers)
	}

	create, ok := byName["Create pet"]
	if !ok {
		t.Fatalf("missing create operation, got names %v", keysOf(byName))
	}
	if create.HTTP.BodyType != "json" || !strings.Contains(create.HTTP.BodyText, "Rex") {
		t.Fatalf("unexpected body: %s / %s", create.HTTP.BodyType, create.HTTP.BodyText)
	}

	pet, ok := byName["Get pet"]
	if !ok {
		t.Fatalf("missing get operation, got names %v", keysOf(byName))
	}
	// path 参数有示例值时替换掉占位符。
	if pet.HTTP.URL != "https://api.example.com/v1/pets/42" {
		t.Fatalf("unexpected path parameter substitution: %s", pet.HTTP.URL)
	}
}

func TestParseSwaggerJSON(t *testing.T) {
	document := map[string]any{
		"swagger":  "2.0",
		"info":     map[string]any{"title": "Legacy"},
		"schemes":  []any{"http"},
		"host":     "legacy.example.com:8080",
		"basePath": "/api",
		"paths": map[string]any{
			"/users/{id}": map[string]any{
				"get": map[string]any{
					"summary": "Get user",
					"tags":    []any{"Users"},
					"parameters": []any{
						map[string]any{"name": "id", "in": "path", "required": true, "type": "string", "example": "42"},
						map[string]any{"name": "verbose", "in": "query", "type": "boolean", "default": true},
					},
					"responses": map[string]any{"200": map[string]any{"description": "ok"}},
				},
			},
			"/users": map[string]any{
				"post": map[string]any{
					"summary":  "Create user",
					"consumes": []any{"application/json"},
					"parameters": []any{
						map[string]any{
							"name": "body",
							"in":   "body",
							"schema": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"name": map[string]any{"type": "string", "default": "Ann"},
								},
							},
						},
					},
					"responses": map[string]any{"201": map[string]any{"description": "created"}},
				},
			},
		},
	}
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("cannot encode fixture: %v", err)
	}
	plan, failure := Parse(string(raw), "legacy.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Format != "swagger2" || plan.BaseURL != "http://legacy.example.com:8080/api" {
		t.Fatalf("unexpected header: %+v", plan)
	}
	byName := map[string]values.PlannedRequest{}
	for _, request := range plan.Requests {
		byName[request.Name] = request
	}
	get, ok := byName["Get user"]
	if !ok {
		t.Fatalf("missing GET, got %v", keysOf(byName))
	}
	if get.HTTP.URL != "http://legacy.example.com:8080/api/users/42" {
		t.Fatalf("unexpected url: %s", get.HTTP.URL)
	}
	if len(get.HTTP.Params) != 1 || get.HTTP.Params[0].Value != "true" {
		t.Fatalf("unexpected query params: %+v", get.HTTP.Params)
	}
	create, ok := byName["Create user"]
	if !ok {
		t.Fatalf("missing POST, got %v", keysOf(byName))
	}
	if create.HTTP.BodyType != "json" || !strings.Contains(create.HTTP.BodyText, "Ann") {
		t.Fatalf("unexpected body: %s / %s", create.HTTP.BodyType, create.HTTP.BodyText)
	}
}

func TestParseSwaggerUnquotedVersion(t *testing.T) {
	// YAML 会把未加引号的 2.0 读成数字，检测逻辑不能因此漏掉 Swagger 2.0。
	content := "swagger: 2.0\ninfo:\n  title: Numeric\npaths:\n  /ping:\n    get:\n      responses:\n        '200': {description: ok}\n"
	plan, failure := Parse(content, "numeric.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Format != "swagger2" || len(plan.Requests) != 1 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
}

const postmanJSON = `{
  "info": {
    "name": "Team API",
    "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"
  },
  "variable": [
    {"key": "baseUrl", "value": "https://postman.example.com"}
  ],
  "auth": {
    "type": "bearer",
    "bearer": [{"key": "token", "value": "{{token}}"}]
  },
  "item": [
    {
      "name": "Users",
      "item": [
        {
          "name": "Admin",
          "item": [
            {
              "name": "List users",
              "request": {
                "method": "GET",
                "header": [{"key": "X-Trace", "value": "1"}],
                "url": {
                  "raw": "{{baseUrl}}/users?page=2",
                  "query": [{"key": "page", "value": "2"}]
                }
              }
            },
            {
              "name": "Create user",
              "request": {
                "method": "POST",
                "header": [
                  {"key": "Content-Type", "value": "application/json"},
                  {"key": "X-Skip", "value": "x", "disabled": true}
                ],
                "body": {
                  "mode": "raw",
                  "raw": "{\n  \"name\": \"Ann\"\n}",
                  "options": {"raw": {"language": "json"}}
                },
                "url": "{{baseUrl}}/users"
              }
            }
          ]
        }
      ]
    },
    {
      "name": "Health",
      "request": {
        "method": "GET",
        "url": "https://postman.example.com/health"
      }
    }
  ]
}`

func TestParsePostmanCollection(t *testing.T) {
	plan, failure := Parse(postmanJSON, "team.postman_collection.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Format != "postman" || plan.Title != "Team API" {
		t.Fatalf("unexpected header: %+v", plan)
	}
	if len(plan.Requests) != 3 {
		t.Fatalf("expected 3 requests, got %d", len(plan.Requests))
	}
	wantFolders := []string{"Users", "Users/Admin"}
	if strings.Join(plan.Folders, "|") != strings.Join(wantFolders, "|") {
		t.Fatalf("unexpected folders: %v", plan.Folders)
	}
	if len(plan.Variables) != 1 || plan.Variables[0].Name != "baseUrl" {
		t.Fatalf("unexpected collection variables: %+v", plan.Variables)
	}

	byName := map[string]values.PlannedRequest{}
	for _, request := range plan.Requests {
		byName[request.Name] = request
	}
	list, ok := byName["List users"]
	if !ok {
		t.Fatalf("missing request, got %v", keysOf(byName))
	}
	if list.Folder != "Users/Admin" {
		t.Fatalf("unexpected folder: %q", list.Folder)
	}
	// 有 query 行时 raw 里的查询串要去掉，避免参数重复。
	if list.HTTP.URL != "{{baseUrl}}/users" {
		t.Fatalf("unexpected url: %q", list.HTTP.URL)
	}
	if len(list.HTTP.Params) != 1 || list.HTTP.Params[0].Value != "2" {
		t.Fatalf("unexpected params: %+v", list.HTTP.Params)
	}
	if headerValueOf(list.HTTP.Headers, "Authorization") != "Bearer {{token}}" {
		t.Fatalf("unexpected inherited auth: %+v", list.HTTP.Headers)
	}
	if headerValueOf(list.HTTP.Headers, "X-Trace") != "1" {
		t.Fatalf("missing header: %+v", list.HTTP.Headers)
	}

	create, ok := byName["Create user"]
	if !ok {
		t.Fatalf("missing create request, got %v", keysOf(byName))
	}
	if create.HTTP.BodyType != "json" || !strings.Contains(create.HTTP.BodyText, "Ann") {
		t.Fatalf("unexpected body: %+v", create.HTTP)
	}
	if headerValueOf(create.HTTP.Headers, "X-Skip") != "" {
		t.Fatalf("disabled header should be skipped: %+v", create.HTTP.Headers)
	}

	// {{token}} 不在集合变量里：预览要提前提示，发送前会被前端的变量检查拦下。
	if !hasNotice(plan.Warnings, "missingCollectionVariable", "token") {
		t.Fatalf("expected a missing variable warning, got %+v", plan.Warnings)
	}
}

func TestParsePostmanMultipartKeepsEncoding(t *testing.T) {
	content := `{
	  "info": {"name": "Uploads", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
	  "item": [{
	    "name": "Upload",
	    "request": {
	      "method": "POST",
	      "url": "https://example.com/upload",
	      "body": {
	        "mode": "formdata",
	        "formdata": [
	          {"key": "note", "value": "hi", "type": "text"},
	          {"key": "file", "src": "/tmp/a.png", "type": "file"}
	        ]
	      }
	    }
	  }]
	}`
	plan, failure := Parse(content, "upload.json")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	request := plan.Requests[0]
	// formdata 的编码就是 multipart，不该被降级成 urlencoded。
	if request.HTTP.BodyType != "multipart" || len(request.HTTP.FormRows) != 1 {
		t.Fatalf("unexpected body: %+v", request.HTTP)
	}
	if !hasNotice(plan.Warnings, "multipartFilesDropped", "file") {
		t.Fatalf("expected a dropped-file warning, got %+v", plan.Warnings)
	}
}

func TestParseOpenAPIMultipartKeepsEncoding(t *testing.T) {
	content := `
openapi: 3.0.1
info: {title: Upload}
paths:
  /upload:
    post:
      requestBody:
        content:
          multipart/form-data:
            schema:
              type: object
              properties:
                note: {type: string, example: hi}
                file: {type: string, format: binary}
      responses:
        '200': {description: ok}
`
	plan, failure := Parse(content, "upload.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	http := plan.Requests[0].HTTP
	if http.BodyType != "multipart" {
		t.Fatalf("multipart body type lost: %+v", http)
	}
	if len(http.FormRows) != 1 || http.FormRows[0].Name != "note" || http.FormRows[0].Value != "hi" {
		t.Fatalf("text rows should be kept: %+v", http.FormRows)
	}
	if !hasNotice(plan.Warnings, "multipartFilesDropped", "file") {
		t.Fatalf("the binary field must be reported: %+v", plan.Warnings)
	}
}

func TestParseOpenAPIMultipartExampleDoesNotTurnFileIntoText(t *testing.T) {
	content := `
openapi: 3.0.1
info: {title: Upload}
paths:
  /upload:
    post:
      requestBody:
        content:
          multipart/form-data:
            schema:
              type: object
              properties:
                file: {type: string, format: binary}
                threshold: {type: string}
            example:
              file: cmMtdXBsb2FkLTE3NjkxNjUxMTg2NDYtMw==/358.jpg
              threshold: '30'
      responses:
        '200': {description: ok}
`
	plan, failure := Parse(content, "upload.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	http := plan.Requests[0].HTTP
	// example 里给 file 写的只是字符串（常是临时对象路径），不能当文本字段发出去。
	if len(http.FormRows) != 1 || http.FormRows[0].Name != "threshold" {
		t.Fatalf("file example must not become a text row: %+v", http.FormRows)
	}
	if !hasNotice(plan.Warnings, "multipartFilesDropped", "file") {
		t.Fatalf("the binary field must be reported: %+v", plan.Warnings)
	}
}

func TestParseOpenAPIExternalRefIsReported(t *testing.T) {
	// 导入时不能读网络或相邻文件：外部引用的 `$ref` 会被摘掉，请求照常导入，
	// 并给出 externalRef 提示（以前是回退手写解析器，现在统一在加载前处理）。
	content := `
openapi: 3.0.1
info: {title: External}
paths:
  /x:
    get:
      parameters:
        - $ref: './params.yaml#/components/parameters/PageParam'
      responses:
        '200': {description: ok}
`
	plan, failure := Parse(content, "external.yaml")
	if failure != nil {
		t.Fatalf("external refs should not reject the document: %v", failure)
	}
	if len(plan.Requests) != 1 {
		t.Fatalf("unexpected requests: %+v", plan.Requests)
	}
	if !hasNotice(plan.Skipped, "externalRef", "./params.yaml#/components/parameters/PageParam") {
		t.Fatalf("expected an external-ref notice: %+v", plan.Skipped)
	}
	// 提示要带位置：JSON Pointer 指向被摘掉引用的字段。
	for _, notice := range plan.Skipped {
		if notice.Code == "externalRef" && !strings.HasPrefix(notice.Path, "#/paths/") {
			t.Fatalf("external ref needs a JSON Pointer path, got %q", notice.Path)
		}
	}
}

func TestLookupPointerDecodesURIFragments(t *testing.T) {
	doc := map[string]any{
		"components": map[string]any{
			"schemas": map[string]any{"检查内容信息": "found"},
		},
		"a/b":    "slash",
		"~1":     "tilde-one",
		"params": []any{map[string]any{"name": "page"}},
	}
	cases := []struct {
		pointer string
		want    string
		ok      bool
	}{
		{"components/schemas/%E6%A3%80%E6%9F%A5%E5%86%85%E5%AE%B9%E4%BF%A1%E6%81%AF", "found", true},
		{"a~1b", "slash", true},
		// RFC 6901：`~01` 解成 `~1`，所以先替换 `~1` 再替换 `~0`。
		{"~01", "tilde-one", true},
		{"params/0/name", "page", true},
		{"params/2/name", "", false},
		{"components/schemas/%ZZ", "", false},
	}
	for _, tc := range cases {
		got, ok := lookupPointer(doc, tc.pointer)
		if ok != tc.ok {
			t.Fatalf("%s: ok = %v, want %v", tc.pointer, ok, tc.ok)
		}
		if ok && got != tc.want {
			t.Fatalf("%s: got %#v, want %#v", tc.pointer, got, tc.want)
		}
	}
}

func TestParseOpenAPIPercentEncodedRefResolves(t *testing.T) {
	content := `
openapi: 3.0.1
info: {title: Encoded}
paths:
  /checkInfo/save:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                dataJson:
                  $ref: '#/components/schemas/%E6%A3%80%E6%9F%A5%E5%86%85%E5%AE%B9%E4%BF%A1%E6%81%AF'
      responses:
        '200': {description: ok}
components:
  schemas:
    检查内容信息:
      type: object
      properties:
        id: {type: string, example: abc}
        count: {type: integer}
`
	plan, failure := Parse(content, "encoded.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if hasNotice(plan.Skipped, "missingRef", "") {
		t.Fatalf("encoded ref should resolve: %+v", plan.Skipped)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(plan.Requests[0].HTTP.BodyText), &body); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, plan.Requests[0].HTTP.BodyText)
	}
	nested, ok := body["dataJson"].(map[string]any)
	if !ok {
		t.Fatalf("dataJson should be expanded: %#v", body["dataJson"])
	}
	if nested["id"] != "abc" || nested["count"] != float64(0) {
		t.Fatalf("unexpected nested sample: %#v", nested)
	}
}

func TestParseCircularRefDoesNotRecurse(t *testing.T) {
	content := `
openapi: 3.0.3
info: {title: Cycle}
paths:
  /x:
    get:
      parameters:
        - $ref: '#/components/parameters/A'
      responses:
        '200': {description: ok}
components:
  parameters:
    A: {$ref: '#/components/parameters/B'}
    B: {$ref: '#/components/parameters/A'}
`
	plan, failure := Parse(content, "cycle.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if len(plan.Requests) != 1 {
		t.Fatalf("the operation should still be imported: %+v", plan.Requests)
	}
	if len(plan.Requests[0].HTTP.Params) != 0 {
		t.Fatalf("the circular parameter should be skipped: %+v", plan.Requests[0].HTTP.Params)
	}
	// kin 解析器用引用回溯解开环形引用，不再"跳过并提示"；这里确认不会递归爆栈、
	// 也不会把空参数带进请求。
}

func TestParseRejectsOversizedFile(t *testing.T) {
	content := strings.Repeat("a", MaxFileBytes+1)
	_, failure := Parse(content, "huge.json")
	if failure == nil || failure.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected invalid params, got %+v", failure)
	}
	if !strings.Contains(failure.Message, "limit") {
		t.Fatalf("the message should explain the limit: %s", failure.Message)
	}
}

func TestParseRejectsTooManyRequests(t *testing.T) {
	paths := map[string]any{}
	for index := 0; index <= MaxRequests; index++ {
		paths["/p"+strconv.Itoa(index)] = map[string]any{
			"get": map[string]any{"responses": map[string]any{"200": map[string]any{"description": "ok"}}},
		}
	}
	document := map[string]any{
		"openapi": "3.0.0",
		"info":    map[string]any{"title": "Many"},
		"paths":   paths,
	}
	raw, _ := json.Marshal(document)
	_, failure := Parse(string(raw), "many.json")
	if failure == nil || !strings.Contains(failure.Message, "1000") {
		t.Fatalf("expected a limit error, got %+v", failure)
	}
}

func TestParseRejectsDeepFolders(t *testing.T) {
	// 17 层目录超过 MaxFolderDepth。
	var item any = map[string]any{"name": "leaf", "request": map[string]any{"method": "GET", "url": "https://example.com/x"}}
	for depth := 0; depth < MaxFolderDepth+1; depth++ {
		item = map[string]any{"name": "f" + strconv.Itoa(depth), "item": []any{item}}
	}
	document := map[string]any{
		"info": map[string]any{"name": "Deep", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
		"item": []any{item},
	}
	raw, _ := json.Marshal(document)
	_, failure := Parse(string(raw), "deep.json")
	if failure == nil || !strings.Contains(failure.Message, "depth") {
		t.Fatalf("expected a depth error, got %+v", failure)
	}
}

func TestParseReportsSyntaxLine(t *testing.T) {
	_, failure := Parse("openapi: [unclosed\ninfo: {}\n", "broken.yaml")
	if failure == nil {
		t.Fatal("expected a parse error")
	}
	if !strings.Contains(strings.ToLower(failure.Message), "line") {
		t.Fatalf("the parse error should point at a line: %s", failure.Message)
	}
}

func TestParseRejectsUnknownFormat(t *testing.T) {
	_, failure := Parse(`{"hello":"world"}`, "unknown.json")
	if failure == nil || failure.Code != apperr.CodeInvalidParams {
		t.Fatalf("expected invalid params, got %+v", failure)
	}
}

// ---------------------------------------------------------------------------
// 导出
// ---------------------------------------------------------------------------

func exportItems() []values.ExportItem {
	return []values.ExportItem{
		{
			Name:     "List users",
			Folder:   "Users/Admin",
			Protocol: "http",
			HTTP: &values.HTTPRequest{
				Method:   "GET",
				URL:      "https://api.example.com/v1/users?page=2",
				Params:   []values.KeyValue{{Name: "page", Value: "2"}},
				Headers:  []values.KeyValue{{Name: "Authorization", Value: "Bearer abc"}, {Name: "X-Trace", Value: "1"}},
				BodyType: "none",
			},
		},
		{
			Name:     "Create user",
			Folder:   "Users",
			Protocol: "http",
			HTTP: &values.HTTPRequest{
				Method:   "POST",
				URL:      "https://api.example.com/v1/users",
				BodyType: "json",
				BodyText: "{\n  \"name\": \"Ann\",\n  \"age\": 30\n}",
			},
		},
		{
			Name:     "Upload",
			Folder:   "Uploads",
			Protocol: "http",
			HTTP: &values.HTTPRequest{
				Method:   "POST",
				URL:      "https://files.example.com/upload",
				BodyType: "multipart",
				FormRows: []values.FormRow{
					{Kind: "text", Name: "note", Value: "hi"},
					{Kind: "file", Name: "file"},
				},
			},
		},
		{
			Name:     "Stream",
			Folder:   "",
			Protocol: "grpc",
			GRPC:     &values.GRPCRequest{Target: "127.0.0.1:50051", Service: "demo.Demo", Method: "Chat"},
		},
	}
}

func TestParseOpenAPI31Normalizes(t *testing.T) {
	content := `
openapi: 3.1.0
info: {title: V31}
paths:
  /save:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                name:
                  type: [string, 'null']
                  examples: [Ann]
                age:
                  type: integer
                  exclusiveMinimum: 0
                kind: {const: cat}
                tags:
                  type: array
                  prefixItems:
                    - {type: string, example: first}
                pet:
                  $ref: '#/components/schemas/Pet'
                  description: 宠物
      responses:
        '200': {description: ok}
components:
  schemas:
    Pet:
      type: object
      properties:
        id: {type: string, example: p1}
`
	plan, failure := Parse(content, "v31.yaml")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Format != "openapi31" {
		t.Fatalf("3.1 should be detected as openapi31, got %q", plan.Format)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(plan.Requests[0].HTTP.BodyText), &body); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, plan.Requests[0].HTTP.BodyText)
	}
	// `type: [string, null]` + schema 级 examples 数组
	if body["name"] != "Ann" {
		t.Fatalf("3.1 type array / examples were not normalized: %#v", body)
	}
	// 数值型 exclusiveMinimum
	if body["age"] != float64(0) {
		t.Fatalf("3.1 exclusiveMinimum was not normalized: %#v", body)
	}
	// 3.1 的 const / prefixItems
	if body["kind"] != "cat" {
		t.Fatalf("3.1 const was not normalized: %#v", body["kind"])
	}
	tags, ok := body["tags"].([]any)
	if !ok || len(tags) != 1 || tags[0] != "first" {
		t.Fatalf("3.1 prefixItems was not normalized: %#v", body["tags"])
	}
	// $ref 带兄弟字段：description 不能把引用吞掉
	pet, ok := body["pet"].(map[string]any)
	if !ok || pet["id"] != "p1" {
		t.Fatalf("3.1 $ref with siblings was not resolved: %#v", body["pet"])
	}
}

func TestParseWithFormatHint(t *testing.T) {
	swagger := "swagger: \"2.0\"\ninfo:\n  title: Legacy\npaths:\n  /ping:\n    get:\n      responses:\n        '200': {description: ok}\n"
	if _, failure := ParseWithFormat(swagger, "legacy.yaml", "openapi3"); failure == nil {
		t.Fatal("a mismatched format hint must be rejected")
	}
	plan, failure := ParseWithFormat(swagger, "legacy.yaml", "swagger2")
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if plan.Format != "swagger2" {
		t.Fatalf("unexpected format: %q", plan.Format)
	}
	if _, failure := ParseWithFormat(swagger, "legacy.yaml", "markdown"); failure == nil {
		t.Fatal("an unknown format hint must be rejected")
	}
}

func TestBuildOpenAPIRoundTrip(t *testing.T) {
	result, failure := Build(values.ExportParams{
		Target: "openapi3",
		Title:  "Team API",
		Items:  exportItems(),
	})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if result.Exported != 3 {
		t.Fatalf("expected 3 exported requests, got %d", result.Exported)
	}
	if !hasNotice(result.Skipped, "skippedProtocol", "grpc") {
		t.Fatalf("gRPC must be skipped and reported: %+v", result.Skipped)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("the exported document should parse back: %v", parseFailure)
	}
	if len(plan.Requests) != result.Exported {
		t.Fatalf("round-trip lost requests: %d != %d", len(plan.Requests), result.Exported)
	}
	byName := map[string]values.PlannedRequest{}
	for _, request := range plan.Requests {
		byName[request.Name] = request
	}
	list := byName["List users"]
	if list.HTTP.Method != "GET" || list.Folder != "Users/Admin" {
		t.Fatalf("unexpected round-trip request: %+v", list)
	}
	if !strings.Contains(list.HTTP.URL, "/users") || headerValueOf(list.HTTP.Headers, "X-Trace") != "1" {
		t.Fatalf("unexpected round-trip url/header: %+v", list.HTTP)
	}
	if len(list.HTTP.Params) != 1 || list.HTTP.Params[0].Name != "page" || list.HTTP.Params[0].Value != "2" {
		t.Fatalf("query params were lost: %+v", list.HTTP.Params)
	}
	create := byName["Create user"]
	if create.HTTP.BodyType != "json" || !strings.Contains(create.HTTP.BodyText, "Ann") {
		t.Fatalf("unexpected round-trip body: %+v", create.HTTP)
	}
	// 文件内容进不了文档，但"文件字段"能表达：导出写 format: binary，再导入仍然
	// 是 multipart，并提示补选文件。
	upload, ok := byName["Upload"]
	if !ok {
		t.Fatalf("multipart request was lost: %v", keysOf(byName))
	}
	if upload.HTTP.BodyType != "multipart" {
		t.Fatalf("multipart encoding was lost: %+v", upload.HTTP)
	}
	if !hasNotice(plan.Warnings, "multipartFilesDropped", "file") {
		t.Fatalf("the file field must be reported on import: %+v", plan.Warnings)
	}
}

func TestBuildOpenAPI31RoundTrip(t *testing.T) {
	result, failure := Build(values.ExportParams{
		Target: "openapi31",
		Title:  "Team API",
		Items:  exportItems(),
	})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if result.Target != "openapi31" {
		t.Fatalf("unexpected target: %q", result.Target)
	}
	if !strings.Contains(result.Content, `"openapi": "3.1.0"`) {
		t.Fatalf("3.1 export should declare the version: %s", result.Content)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("the exported document should parse back: %v", parseFailure)
	}
	if plan.Format != "openapi31" {
		t.Fatalf("round-trip should keep 3.1, got %q", plan.Format)
	}
	if len(plan.Requests) != result.Exported {
		t.Fatalf("round-trip lost requests: %d != %d", len(plan.Requests), result.Exported)
	}
	var upload values.PlannedRequest
	found := false
	for _, request := range plan.Requests {
		if request.Name == "Upload" {
			upload, found = request, true
		}
	}
	if !found {
		t.Fatalf("multipart request was lost")
	}
	if upload.HTTP.BodyType != "multipart" {
		t.Fatalf("multipart encoding was lost: %q", upload.HTTP.BodyType)
	}
}

func TestBuildPostmanRoundTrip(t *testing.T) {
	result, failure := Build(values.ExportParams{
		Target: "postman",
		Title:  "Team API",
		Items:  exportItems(),
		Variables: []values.ExportVariable{
			{Name: "baseUrl", Value: "https://api.example.com"},
			{Name: "token", Value: "secret", Secret: true},
		},
	})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	if result.Exported != 3 {
		t.Fatalf("expected 3 exported requests, got %d", result.Exported)
	}
	if strings.Contains(result.Content, "secret") {
		t.Fatal("secret variables must not be exported")
	}
	if !strings.Contains(result.Content, "baseUrl") {
		t.Fatal("non-secret variables should be exported")
	}

	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("the exported collection should parse back: %v", parseFailure)
	}
	if len(plan.Requests) != 3 {
		t.Fatalf("round-trip lost requests: %d", len(plan.Requests))
	}
	if len(plan.Folders) != 3 {
		t.Fatalf("unexpected round-trip folders: %v", plan.Folders)
	}
	byName := map[string]values.PlannedRequest{}
	for _, request := range plan.Requests {
		byName[request.Name] = request
	}
	list := byName["List users"]
	if list.HTTP.Method != "GET" || list.Folder != "Users/Admin" {
		t.Fatalf("unexpected round-trip request: %+v", list)
	}
	if headerValueOf(list.HTTP.Headers, "X-Trace") != "1" {
		t.Fatalf("headers were lost: %+v", list.HTTP.Headers)
	}
	if len(list.HTTP.Params) != 1 || list.HTTP.Params[0].Name != "page" || list.HTTP.Params[0].Value != "2" {
		t.Fatalf("query params were lost: %+v", list.HTTP.Params)
	}
	create := byName["Create user"]
	if create.HTTP.BodyType != "json" || !strings.Contains(create.HTTP.BodyText, "Ann") {
		t.Fatalf("unexpected round-trip body: %+v", create.HTTP)
	}
	if len(plan.Variables) != 1 || plan.Variables[0].Name != "baseUrl" {
		t.Fatalf("collection variables should survive the round-trip: %+v", plan.Variables)
	}
}

func TestBuildPostmanKeepsQueryAndParams(t *testing.T) {
	result, failure := Build(values.ExportParams{
		Target: "postman",
		Title:  "Query",
		Items: []values.ExportItem{{
			Name:     "Search",
			Protocol: "http",
			HTTP: &values.HTTPRequest{
				Method: "GET",
				URL:    "https://api.example.com/search?q=a b",
				Params: []values.KeyValue{{Name: "page", Value: "2"}},
			},
		}},
	})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	request := plan.Requests[0]
	if request.HTTP.URL != "https://api.example.com/search" {
		t.Fatalf("unexpected round-trip url: %q", request.HTTP.URL)
	}
	// 原有查询串被拆成参数行，并带上 params 里的 page。
	if len(request.HTTP.Params) != 2 {
		t.Fatalf("unexpected round-trip params: %+v", request.HTTP.Params)
	}
	if request.HTTP.Params[0].Name != "q" || request.HTTP.Params[0].Value != "a b" {
		t.Fatalf("inline query was lost: %+v", request.HTTP.Params)
	}
	if request.HTTP.Params[1].Name != "page" || request.HTTP.Params[1].Value != "2" {
		t.Fatalf("structured params were lost: %+v", request.HTTP.Params)
	}
}

func TestBuildRejectsEmptyOrUnsupported(t *testing.T) {
	// 空选择 / 未知目标属于调用方参数错误。
	if _, failure := Build(values.ExportParams{Target: "openapi3"}); failure == nil {
		t.Fatal("an empty selection must be rejected")
	}
	if _, failure := Build(values.ExportParams{Target: "yaml", Items: exportItems()}); failure == nil {
		t.Fatal("an unknown target must be rejected")
	}

	// "一条都导不出来"不算调用错误：返回 exported=0 + 跳过原因，
	// 由前端给本地化提示并决定不写文件（后端只说英文，直接抛给用户看不懂）。
	onlyGRPC := []values.ExportItem{{Name: "Call", Protocol: "grpc", GRPC: &values.GRPCRequest{}}}
	result, failure := Build(values.ExportParams{Target: "openapi3", Items: onlyGRPC})
	if failure != nil {
		t.Fatalf("unexpected failure: %v", failure)
	}
	if result.Exported != 0 || len(result.Skipped) == 0 {
		t.Fatalf("grpc-only selection should report skips: %+v", result)
	}
	invalid := []values.ExportItem{{
		Name:     "Broken",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "not a url"},
	}}
	result, failure = Build(values.ExportParams{Target: "openapi3", Items: invalid})
	if failure != nil {
		t.Fatalf("unexpected failure: %v", failure)
	}
	if result.Exported != 0 || len(result.Skipped) == 0 {
		t.Fatalf("invalid url should report skips: %+v", result)
	}
}

func TestBuildOpenAPIInlineQuery(t *testing.T) {
	// 只把查询参数写在 URL 里的请求，导出 OpenAPI 时也要变成 parameters。
	items := []values.ExportItem{{
		Name:     "Search",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/search?q=a b&page=2"},
	}}
	result, failure := Build(values.ExportParams{Target: "openapi3", Title: "Query", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	params := plan.Requests[0].HTTP.Params
	if len(params) != 2 {
		t.Fatalf("inline query was lost: %+v", params)
	}
	if params[0].Name != "q" || params[0].Value != "a b" {
		t.Fatalf("unexpected param: %+v", params[0])
	}
}

func TestBuildExportFileNamesAndSyntax(t *testing.T) {
	items := []values.ExportItem{{
		Name:     "List",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/users"},
	}}
	// 文件名要跟格式对得上：OpenAPI / Swagger 用规范建议的根文档名，
	// Postman 用官方的 <集合名>.postman_collection.json。
	cases := []struct {
		target string
		syntax string
		file   string
		yaml   bool
	}{
		// OpenAPI / Swagger 用规范建议的根文档名，不拼标题。
		{"openapi3", "", "openapi.json", false},
		{"openapi3", "yaml", "openapi.yaml", true},
		{"swagger2", "", "swagger.json", false},
		{"swagger2", "yaml", "swagger.yaml", true},
		// Postman 沿用官方导出名：<集合名>.postman_collection.json。
		{"postman", "yaml", "demo.postman_collection.json", false},
	}
	for _, tc := range cases {
		result, failure := Build(values.ExportParams{Target: tc.target, Syntax: tc.syntax, Title: "demo", Items: items})
		if failure != nil {
			t.Fatalf("%s/%s: unexpected error: %v", tc.target, tc.syntax, failure)
		}
		if result.FileName != tc.file {
			t.Fatalf("%s/%s: file name %q, want %q", tc.target, tc.syntax, result.FileName, tc.file)
		}
		isYAML := strings.HasPrefix(result.Content, "info:") || strings.Contains(result.Content, "\npaths:")
		if isYAML != tc.yaml {
			t.Fatalf("%s/%s: yaml=%v, content head: %q", tc.target, tc.syntax, isYAML, firstLine(result.Content))
		}
	}
}

func firstLine(text string) string {
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		return text[:index]
	}
	return text
}

func TestBuildSwagger2RoundTrip(t *testing.T) {
	// Swagger 2.0 导出：host / schemes 从 URL 推出，query 与 body 各自落到正确位置，
	// 再导入回来 URL、参数、JSON 正文都不丢。
	items := []values.ExportItem{{
		Name:     "Create pet",
		Folder:   "Pets",
		Protocol: "http",
		HTTP: &values.HTTPRequest{
			Method:   "POST",
			URL:      "https://api.example.com/v1/pets?debug=1",
			BodyType: "json",
			BodyText: `{"name":"Tom"}`,
			Headers:  []values.KeyValue{{Name: "X-Trace", Value: "abc"}},
		},
	}}
	result, failure := Build(values.ExportParams{Target: "swagger2", Title: "Swagger", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(result.Content), &document); err != nil {
		t.Fatalf("cannot decode document: %v", err)
	}
	if document["swagger"] != "2.0" {
		t.Fatalf("unexpected swagger version: %v", document["swagger"])
	}
	if document["host"] != "api.example.com" {
		t.Fatalf("unexpected host: %v", document["host"])
	}
	operation := asMap(asMap(document["paths"])["/v1/pets"])["post"]
	params := asSlice(asMap(operation)["parameters"])
	var sawQuery, sawBody, sawHeader bool
	for _, raw := range params {
		param := asMap(raw)
		switch param["in"] {
		case "query":
			sawQuery = param["name"] == "debug" && param["type"] == "string"
		case "header":
			sawHeader = param["name"] == "X-Trace"
		case "body":
			sawBody = asMap(param["schema"])["type"] == "object"
		}
	}
	if !sawQuery || !sawBody || !sawHeader {
		t.Fatalf("missing parameters: query=%v body=%v header=%v (%v)", sawQuery, sawBody, sawHeader, params)
	}

	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	request := plan.Requests[0].HTTP
	if request.URL != "https://api.example.com/v1/pets" {
		t.Fatalf("url was not restored: %q", request.URL)
	}
	// 内联查询串会被拆成结构化参数，这是文档格式的常规做法（与 OpenAPI 导出一致）。
	if len(request.Params) != 1 || request.Params[0].Name != "debug" {
		t.Fatalf("inline query was not restored: %+v", request.Params)
	}
	if request.BodyType != "json" || request.BodyText == "" {
		t.Fatalf("body was not restored: %q %q", request.BodyType, request.BodyText)
	}
	if plan.Requests[0].Folder != "Pets" {
		t.Fatalf("folder was not restored: %q", plan.Requests[0].Folder)
	}
}

func TestBuildSwagger2TemplatedServer(t *testing.T) {
	// 使用 {{baseUrl}} 的请求：Swagger 没有 servers，用 x-dbx-server 保住基础地址。
	items := []values.ExportItem{{
		Name:     "List",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "{{baseUrl}}/users"},
	}}
	result, failure := Build(values.ExportParams{Target: "swagger2", Title: "Templated", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	if plan.Requests[0].HTTP.URL != "{{baseUrl}}/users" {
		t.Fatalf("templated base url was lost: %q", plan.Requests[0].HTTP.URL)
	}
}

func TestBuildOpenAPIEnvironmentExtension(t *testing.T) {
	// OpenAPI 没有集合变量：环境写成 x-dbx-variables 扩展，secret 不落地。
	items := []values.ExportItem{{
		Name:     "Get user",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/users"},
	}}
	result, failure := Build(values.ExportParams{
		Target: "openapi3",
		Title:  "Env",
		Items:  items,
		Variables: []values.ExportVariable{
			{Name: "baseUrl", Value: "https://api.example.com"},
			{Name: "token", Value: "secret", Secret: true},
		},
	})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(result.Content), &document); err != nil {
		t.Fatalf("cannot decode document: %v", err)
	}
	extension, ok := document["x-dbx-variables"].(map[string]any)
	if !ok {
		t.Fatalf("missing x-dbx-variables: %v", document["x-dbx-variables"])
	}
	if extension["baseUrl"] != "https://api.example.com" {
		t.Fatalf("unexpected baseUrl: %v", extension["baseUrl"])
	}
	if _, leaked := extension["token"]; leaked {
		t.Fatalf("secret variable leaked: %v", extension)
	}
}

func TestBuildOpenAPIPathTemplate(t *testing.T) {
	// `{id}` 是 OpenAPI 的路径模板，导出再导入必须原样保留。
	items := []values.ExportItem{{
		Name:     "Get user",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "https://api.example.com/users/{id}"},
	}}
	result, failure := Build(values.ExportParams{Target: "openapi3", Title: "Paths", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	if plan.Requests[0].HTTP.URL != "https://api.example.com/users/{id}" {
		t.Fatalf("unexpected round-trip url: %q", plan.Requests[0].HTTP.URL)
	}
}

func TestBuildOpenAPITemplatedURL(t *testing.T) {
	// 使用 {{baseUrl}} 的请求也要能导出：servers 里保留模板，再导入后 URL 不变。
	items := []values.ExportItem{{
		Name:     "Templated",
		Protocol: "http",
		HTTP:     &values.HTTPRequest{Method: "GET", URL: "{{baseUrl}}/users"},
	}}
	result, failure := Build(values.ExportParams{Target: "openapi3", Title: "Templated", Items: items})
	if failure != nil {
		t.Fatalf("unexpected error: %v", failure)
	}
	plan, parseFailure := Parse(result.Content, result.FileName)
	if parseFailure != nil {
		t.Fatalf("unexpected parse error: %v", parseFailure)
	}
	if plan.Requests[0].HTTP.URL != "{{baseUrl}}/users" {
		t.Fatalf("unexpected round-trip url: %q", plan.Requests[0].HTTP.URL)
	}
}

// ---------------------------------------------------------------------------
// 断言辅助
// ---------------------------------------------------------------------------

func hasNotice(notices []values.CollectionNotice, code, detail string) bool {
	for _, notice := range notices {
		if notice.Code != code {
			continue
		}
		if detail == "" || notice.Detail == detail {
			return true
		}
	}
	return false
}

func headerValueOf(headers []values.KeyValue, name string) string {
	for _, header := range headers {
		if strings.EqualFold(header.Name, name) {
			return header.Value
		}
	}
	return ""
}

func keysOf(requests map[string]values.PlannedRequest) []string {
	names := make([]string, 0, len(requests))
	for name := range requests {
		names = append(names, name)
	}
	return names
}
