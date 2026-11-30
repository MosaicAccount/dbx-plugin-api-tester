package collection

import (
	"strconv"
	"strings"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

// OpenAPI 3.1 支持：把 3.1 新写法降级成 3.0 等价形式后复用同一套映射，
// 以及外部引用的收集与提示（3.0 / 3.1 / Swagger 共用）。

// ---------------------------------------------------------------------------
// 外部引用
// ---------------------------------------------------------------------------

// externalRef 是被摘掉的外部引用，Path 是它所在位置的 JSON Pointer。
type externalRef struct {
	Ref  string
	Path string
}

// reportExternalRefs 在解析前把外部引用从文档里摘掉，并逐条提示位置。
//
// 导入时拿不到源文件路径、也不能联网，外部引用无法解析：先摘掉再走解析，
// 引用所在位置按缺省值处理，提示里带上 JSON Pointer 方便定位。
func reportExternalRefs(ctx *parseContext, doc map[string]any) {
	for _, ref := range stripExternalRefs(doc) {
		ctx.skip("externalRef", ref.Path, ref.Ref)
	}
}

func stripExternalRefs(doc map[string]any) []externalRef {
	refs := make([]externalRef, 0, 2)
	var walk func(any, string)
	walk = func(node any, pointer string) {
		switch typed := node.(type) {
		case map[string]any:
			if ref, ok := typed["$ref"].(string); ok && !strings.HasPrefix(ref, "#/") {
				delete(typed, "$ref")
				refs = append(refs, externalRef{Ref: ref, Path: "#" + pointer})
			}
			for key, value := range typed {
				walk(value, pointer+"/"+escapePointerToken(key))
			}
		case []any:
			for index, value := range typed {
				walk(value, pointer+"/"+strconv.Itoa(index))
			}
		}
	}
	walk(doc, "")
	return refs
}

// escapePointerToken 按 RFC 6901 转义 JSON Pointer 的一段。
func escapePointerToken(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

// ---------------------------------------------------------------------------
// OpenAPI 3.1
// ---------------------------------------------------------------------------

// parseOpenAPI31 解析 3.1 文档：先把 3.1 新写法降级成 3.0 等价形式，再复用
// 同一套映射。这样 3.0/3.1 只有"入口差异"，不维护第二套解析器。
func parseOpenAPI31(doc map[string]any) (*values.ImportPlan, *apperr.Error) {
	normalizeOpenAPI31(doc, 0)
	return parseOpenAPIWithFormat(doc, "openapi31")
}

// normalizeOpenAPI31 就地改写 3.0 无法表达的 3.1 写法。
//
// depth 用来截断 YAML 别名造成的递归结构；正常文档远小于这个深度。
func normalizeOpenAPI31(node any, depth int) {
	if depth > 64 {
		return
	}
	switch typed := node.(type) {
	case map[string]any:
		normalizeOpenAPI31Node(typed)
		for _, value := range typed {
			normalizeOpenAPI31(value, depth+1)
		}
	case []any:
		for _, value := range typed {
			normalizeOpenAPI31(value, depth+1)
		}
	}
}

func normalizeOpenAPI31Node(node map[string]any) {
	// `type: [string, "null"]` → `type: string` + `nullable: true`
	if raw, ok := node["type"].([]any); ok {
		types := make([]string, 0, len(raw))
		nullable := false
		for _, item := range raw {
			name, isText := item.(string)
			if !isText {
				continue
			}
			if name == "null" {
				nullable = true
				continue
			}
			types = append(types, name)
		}
		switch {
		case len(types) > 0:
			node["type"] = types[0]
			if nullable {
				node["nullable"] = true
			}
		case nullable:
			delete(node, "type")
			node["nullable"] = true
		}
	}

	// 3.1 的 `exclusiveMinimum: 5` → 3.0 的 `minimum: 5` + `exclusiveMinimum: true`
	if bound, ok := numericValue(node["exclusiveMinimum"]); ok {
		if _, has := node["minimum"]; !has {
			node["minimum"] = bound
		}
		node["exclusiveMinimum"] = true
	}
	if bound, ok := numericValue(node["exclusiveMaximum"]); ok {
		if _, has := node["maximum"]; !has {
			node["maximum"] = bound
		}
		node["exclusiveMaximum"] = true
	}

	// 3.1 允许 `$ref` 和 description 等兄弟字段并存；3.0 的实现只会取 $ref。
	// 包成 allOf 之后两边的约束都保留。
	if ref, ok := node["$ref"].(string); ok {
		siblings := false
		for key := range node {
			if key != "$ref" {
				siblings = true
				break
			}
		}
		if siblings {
			branches, _ := node["allOf"].([]any)
			node["allOf"] = append(branches, map[string]any{"$ref": ref})
			delete(node, "$ref")
		}
	}

	// schema 级的 `examples` 数组在 3.0 里没有对应字段，取第一条当 example。
	if _, has := node["example"]; !has {
		if list, ok := node["examples"].([]any); ok && len(list) > 0 {
			node["example"] = list[0]
		}
	}

	// 3.1 的 `const` 是"唯一值"，3.0 用单值 enum 表达。
	if value, ok := node["const"]; ok {
		if _, has := node["enum"]; !has {
			node["enum"] = []any{value}
		}
	}

	// 3.1 的元组（prefixItems）在 3.0 没有对应写法；取首元素近似成 items，
	// 至少示例能生成结构正确的数组（元组的其它位置无法表达）。
	if _, has := node["items"]; !has {
		if list, ok := node["prefixItems"].([]any); ok && len(list) > 0 {
			node["items"] = list[0]
		}
	}
}

func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	}
	return 0, false
}
