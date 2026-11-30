// Package collection 解析与生成 API 集合文件：OpenAPI 3.x、Swagger 2.0 与 Postman v2.1。
//
// 为什么放在 sidecar：YAML、$ref、schema 归一化在 Go 里更可控；UI 侧没有 Node，
// 引一个 YAML 库会显著增大构建产物。这里只做"文件 ↔ 导入计划 / 导出文档"的纯计算，
// 不碰宿主存储，也不写日志（集合里可能有凭据片段）。
package collection

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/jlian/dbx-plugin-api-tester/internal/apperr"
	"github.com/jlian/dbx-plugin-api-tester/internal/values"
)

const (
	// MaxFileBytes 是导入文件的上限。预览结果要装进一次 JSON-RPC 响应，
	// 远超这个尺寸的文档基本也超出了工作台能展示的范围。
	MaxFileBytes = 2 << 20
	// MaxRequests 是单次导入 / 导出的请求条数上限。
	MaxRequests = 1000
	// MaxFolderDepth 是目录层级上限（"a/b" 记为 2 层）。
	MaxFolderDepth = 16
	// MaxExportBytes 限制导出文档大小，避免一次返回撑爆桥接消息。
	MaxExportBytes = 1500 * 1024
	// maxNotices 限制警告 / 跳过条数，避免一份坏文件把预览刷成一堵墙。
	maxNotices = 50
)

// Parse 按文档内容自动识别格式。
func Parse(content, fileName string) (*values.ImportPlan, *apperr.Error) {
	return ParseWithFormat(content, fileName, "")
}

// ParseWithFormat 用调用方指定的格式解析；format 为空时自动识别。
//
// 取值与 ImportPlan.Format 一致：openapi3 / openapi31 / swagger2 / postman。
// 前端在导入弹窗里让用户显式选择，选了就按选的解析器走，和文件声明的版本不一致
// 时给出可操作的错误，而不是悄悄换成别的解析器。
func ParseWithFormat(content, fileName, format string) (*values.ImportPlan, *apperr.Error) {
	doc, failure := decodeDocument(content, fileName)
	if failure != nil {
		return nil, failure
	}

	chosen := strings.ToLower(strings.TrimSpace(format))
	switch chosen {
	case "":
		chosen = detectFormat(doc)
	case "openapi3", "openapi31", "swagger2", "postman":
		if failure := validateFormatHint(doc, chosen); failure != nil {
			return nil, failure
		}
	default:
		return nil, apperr.Invalid("Unknown import format %q.", format)
	}

	switch chosen {
	case "":
		return nil, unsupportedFormat(doc)
	case "openapi3":
		return finishPlan(parseOpenAPI(doc))
	case "openapi31":
		return finishPlan(parseOpenAPI31(doc))
	case "swagger2":
		return finishPlan(parseSwagger(doc))
	case "postman":
		plan, failure := parsePostman(doc)
		return finishPlan(plan, failure)
	}
	return nil, unsupportedFormat(doc)
}

// validateFormatHint 确认文件确实属于用户选的格式族，避免用错解析器后报出
// 一堆莫名其妙的字段错误。
func validateFormatHint(doc map[string]any, format string) *apperr.Error {
	switch format {
	case "openapi3", "openapi31":
		if _, ok := doc["openapi"]; !ok {
			return apperr.Invalid("This file is not an OpenAPI document; check the selected format.")
		}
	case "swagger2":
		if _, ok := doc["swagger"]; !ok {
			return apperr.Invalid("This file is not a Swagger 2.0 document; check the selected format.")
		}
	case "postman":
		if _, ok := doc["item"]; !ok {
			return apperr.Invalid("This file is not a Postman collection; check the selected format.")
		}
	}
	return nil
}

// finishPlan 做跨格式的收尾校验：空结果与条数上限都在这里统一拒绝。
func finishPlan(plan *values.ImportPlan, failure *apperr.Error) (*values.ImportPlan, *apperr.Error) {
	if failure != nil {
		return nil, failure
	}
	if plan == nil {
		return nil, apperr.Internal("the collection parser returned no plan")
	}
	if len(plan.Requests) == 0 {
		return nil, apperr.Invalid("No requests were found in this collection.")
	}
	if len(plan.Requests) > MaxRequests {
		return nil, apperr.Invalid("The collection has %d requests; the limit is %d.", len(plan.Requests), MaxRequests)
	}
	sort.Strings(plan.Folders)
	return plan, nil
}

// decodeDocument 把 JSON / YAML 统一解成 map。
//
// yaml.v3 同时接受 JSON（JSON 是 YAML 的子集），所以只留一条解析路径；
// 语法错误里带行号，前端可以直接显示"第几行"。
func decodeDocument(content, fileName string) (map[string]any, *apperr.Error) {
	if strings.TrimSpace(content) == "" {
		return nil, apperr.Invalid("The file is empty.")
	}
	if len(content) > MaxFileBytes {
		return nil, apperr.Invalid(
			"The file is %d bytes; the limit is %d bytes.",
			len(content),
			MaxFileBytes,
		)
	}
	var document any
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		return nil, apperr.Invalid("Cannot parse %s: %s", displayName(fileName), err.Error())
	}
	doc, ok := document.(map[string]any)
	if !ok {
		return nil, apperr.Invalid("%s is not a collection document: the top level must be an object.", displayName(fileName))
	}
	return doc, nil
}

func displayName(fileName string) string {
	name := strings.TrimSpace(fileName)
	if name == "" {
		return "the file"
	}
	return name
}

// detectFormat 按文档特征识别格式；识别不出时交给调用方给出可操作的错误。
func detectFormat(doc map[string]any) string {
	if value, ok := doc["openapi"]; ok {
		if openAPIMajorVersion(value) == 3 {
			if openAPIMinorVersion(value) >= 1 {
				return "openapi31"
			}
			return "openapi3"
		}
	}
	if value, ok := doc["swagger"]; ok {
		// YAML 会把未加引号的 `2.0` 读成数字，两种写法都要认。
		version := strings.TrimSpace(asStringValue(value))
		if version == "2.0" || version == "2" {
			return "swagger2"
		}
	}
	if _, ok := doc["info"]; ok {
		if _, ok := doc["item"]; ok {
			return "postman"
		}
	}
	return ""
}

// openAPIMajorVersion 取 `openapi` 字段的主版本号。
//
// YAML 把未加引号的 `3.0` 读成 float64（3），`3` 读成 int，`3.0.0` 只能当字符串；
// 以前按字符串前缀 `3.` 判断，`openapi: 3.0` 会被直接拒绝。这里统一按数值比较。
func openAPIMajorVersion(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	}
	text := strings.TrimSpace(asStringValue(value))
	if text == "" {
		return 0
	}
	if dot := strings.IndexByte(text, '.'); dot >= 0 {
		text = text[:dot]
	}
	major, err := strconv.Atoi(text)
	if err != nil {
		return 0
	}
	return major
}

// openAPIMinorVersion 取次版本号；解析不出来时按 0 处理。
func openAPIMinorVersion(value any) int {
	text := strings.TrimSpace(asStringValue(value))
	if text == "" {
		return 0
	}
	dot := strings.IndexByte(text, '.')
	if dot < 0 || dot+1 >= len(text) {
		return 0
	}
	rest := text[dot+1:]
	if end := strings.IndexFunc(rest, func(r rune) bool { return r == '.' || r == '-' || r == '+' }); end >= 0 {
		rest = rest[:end]
	}
	minor, err := strconv.Atoi(rest)
	if err != nil {
		return 0
	}
	return minor
}

func unsupportedFormat(doc map[string]any) *apperr.Error {
	if value, ok := doc["openapi"]; ok {
		return apperr.Invalid(
			"OpenAPI %s is not supported; import an OpenAPI 3.x document.",
			asStringValue(value),
		)
	}
	if _, ok := doc["swagger"]; ok {
		return apperr.Invalid("Only Swagger 2.0 and OpenAPI 3.x documents can be imported.")
	}
	if _, ok := doc["requests"]; ok {
		return apperr.Invalid("Postman Collection v1 is not supported; export it as v2.1 and try again.")
	}
	return apperr.Invalid(
		"Unrecognized collection format. Supported inputs: OpenAPI 3.x (JSON/YAML), Swagger 2.0 (JSON/YAML) and Postman Collection v2.1.",
	)
}

// ---------------------------------------------------------------------------
// 解析上下文
// ---------------------------------------------------------------------------

// parseContext 收集导入结果与提示，并在超出限额时记录一次失败。
//
// 用"记录后继续"而不是层层返回错误：一份文档里通常只有个别 operation 有问题，
// 能导入的应当照常导入；真正不可恢复的限额问题在结束时统一返回。
type parseContext struct {
	plan    *values.ImportPlan
	notices map[string]bool
	failure *apperr.Error
}

func newParseContext(format, title string) *parseContext {
	return &parseContext{
		plan: &values.ImportPlan{
			Format:   format,
			Title:    title,
			Requests: []values.PlannedRequest{},
		},
		notices: map[string]bool{},
	}
}

// fail 记录第一个致命错误；后续步骤只需要检查 ctx.failure。
func (c *parseContext) fail(format string, args ...any) {
	if c.failure == nil {
		c.failure = apperr.Invalid(format, args...)
	}
}

func (c *parseContext) warn(code, path, detail string) {
	c.appendNotice(&c.plan.Warnings, values.CollectionNotice{Code: code, Path: path, Detail: detail})
}

func (c *parseContext) skip(code, path, detail string) {
	c.appendNotice(&c.plan.Skipped, values.CollectionNotice{Code: code, Path: path, Detail: detail})
}

// appendNotice 去重并限量：同一份文档里 500 个 operation 都缺同一个变量时，
// 预览只需要一条提示。
func (c *parseContext) appendNotice(list *[]values.CollectionNotice, notice values.CollectionNotice) {
	if len(*list) >= maxNotices {
		return
	}
	key := notice.Code + "\x00" + notice.Path + "\x00" + notice.Detail
	if c.notices[key] {
		return
	}
	c.notices[key] = true
	*list = append(*list, notice)
}

// addFolder 归一化目录并登记全部祖先；超出层级上限时记录失败。
func (c *parseContext) addFolder(folder string) string {
	normalized := normalizeFolder(folder)
	if normalized == "" {
		return ""
	}
	if folderDepth(normalized) > MaxFolderDepth {
		c.fail("The folder depth exceeds %d: %s", MaxFolderDepth, normalized)
		return ""
	}
	known := make(map[string]bool, len(c.plan.Folders))
	for _, existing := range c.plan.Folders {
		known[existing] = true
	}
	for _, ancestor := range folderAncestors(normalized) {
		if known[ancestor] {
			continue
		}
		known[ancestor] = true
		c.plan.Folders = append(c.plan.Folders, ancestor)
	}
	return normalized
}

func (c *parseContext) addRequest(request values.PlannedRequest) {
	if len(c.plan.Requests) >= MaxRequests {
		c.fail("The collection has more than %d requests.", MaxRequests)
		return
	}
	c.plan.Requests = append(c.plan.Requests, request)
}

// 导入变量的约束，与前端 model.js 的 VARIABLE_COUNT_LIMIT / VARIABLE_VALUE_LIMIT
// 保持一致：这里先过滤掉一定用不了的条目，避免预览里显示"导入了"、环境里却没有。
const (
	maxImportedVariables    = 200
	maxImportedVariableSize = 16 * 1024
)

var importedVariableNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// importExtensionVariables 读取 `x-dbx-variables`（变量名 → 值的对象）。
//
// 这是我们自己的导出写进 OpenAPI / Swagger 的扩展字段；以前只写不读，
// 带 `{{baseUrl}}` 的请求导出再导入后全部变成缺失变量。
func importExtensionVariables(raw any) []values.ImportVariable {
	mapping := asMap(raw)
	if len(mapping) == 0 {
		return nil
	}
	variables := make([]values.ImportVariable, 0, len(mapping))
	for _, name := range sortedKeys(mapping) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || !importedVariableNamePattern.MatchString(trimmed) {
			continue
		}
		if len(variables) >= maxImportedVariables {
			break
		}
		value := asStringValue(mapping[name])
		if len(value) > maxImportedVariableSize {
			value = strings.ToValidUTF8(value[:maxImportedVariableSize], "")
		}
		variables = append(variables, values.ImportVariable{Name: trimmed, Value: value})
	}
	return variables
}

// ---------------------------------------------------------------------------
// 通用小工具
// ---------------------------------------------------------------------------

func asMap(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

func asSlice(value any) []any {
	list, _ := value.([]any)
	return list
}

// asString 只接受真正的字符串，避免把数字 / 布尔值拼进 URL 或名字。
func asString(value any) string {
	s, _ := value.(string)
	return s
}

// asStringValue 把标量转成字符串；YAML 会把 `2.0` 读成 float，检测版本号时要用它。
func asStringValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return fmt.Sprintf("%t", typed)
	case int:
		return fmt.Sprintf("%d", typed)
	case int64:
		return fmt.Sprintf("%d", typed)
	case float64:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", typed), "0"), ".")
	}
	return ""
}

func asBool(value any) bool {
	typed, _ := value.(bool)
	return typed
}

func dig(value any, keys ...string) any {
	current := value
	for _, key := range keys {
		next, ok := asMap(current)[key]
		if !ok {
			return nil
		}
		current = next
	}
	return current
}

func sortedKeys(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// normalizeFolder 统一分隔符、去掉空段落与首尾斜杠。
func normalizeFolder(value string) string {
	replaced := strings.ReplaceAll(strings.TrimSpace(value), "\\", "/")
	segments := make([]string, 0, 4)
	for _, part := range strings.Split(replaced, "/") {
		part = strings.TrimSpace(part)
		if part == "" || part == "." || part == ".." {
			continue
		}
		segments = append(segments, part)
	}
	return strings.Join(segments, "/")
}

func joinFolder(parent, name string) string {
	if parent == "" {
		return normalizeFolder(name)
	}
	if name == "" {
		return parent
	}
	return normalizeFolder(parent + "/" + name)
}

func folderDepth(folder string) int {
	if folder == "" {
		return 0
	}
	return strings.Count(folder, "/") + 1
}

func folderAncestors(folder string) []string {
	if folder == "" {
		return nil
	}
	parts := strings.Split(folder, "/")
	paths := make([]string, 0, len(parts))
	for index := 1; index <= len(parts); index++ {
		paths = append(paths, strings.Join(parts[:index], "/"))
	}
	return paths
}

// collapseSpaces 把摘要里的换行与连续空白压成单个空格：侧栏一行放不下多行名字。
func collapseSpaces(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// truncateRunes 按字符截断，避免把中文从中间切开。
func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

func requestDisplayName(summary, operationID, method, path string) string {
	name := collapseSpaces(summary)
	if name == "" {
		name = collapseSpaces(operationID)
	}
	if name == "" {
		name = strings.ToUpper(method) + " " + path
	}
	return truncateRunes(name, 120)
}

// collectionTitle 读取 info.title（OpenAPI）或 info.name（Postman），
// 都没有时用 fallback，绝不返回空名字。
func collectionTitle(doc map[string]any, fallback string) string {
	info := asMap(doc["info"])
	title := collapseSpaces(asString(info["title"]))
	if title == "" {
		title = collapseSpaces(asString(info["name"]))
	}
	if title == "" {
		return fallback
	}
	return truncateRunes(title, 120)
}

// joinRequestURL 拼出请求地址。
//
// 纯模板基址（`{{baseUrl}}`）配根路径时不补尾斜杠：导出时 `{{baseUrl}}` 被写成
// server、路径写成 `/`，再导入就成了 `{{baseUrl}}/`——同一个地址变了字符串，变量
// 展开后还会多一个无意义的 `/`。
func joinRequestURL(base, path string) string {
	trimmedBase := strings.TrimSpace(base)
	trimmedPath := strings.TrimSpace(path)
	if trimmedBase != "" && (trimmedPath == "" || trimmedPath == "/") &&
		pathTemplatePattern.FindString(trimmedBase) == trimmedBase {
		return trimmedBase
	}
	return joinURL(trimmedBase, trimmedPath)
}

// joinURL 拼出完整地址；路径为空时补 "/"，基址为空时返回原始路径。
func joinURL(base, path string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	path = strings.TrimSpace(path)
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if base == "" {
		return path
	}
	return base + path
}

// prettyJSON 输出 2 空格缩进的 JSON；失败时退回 fallback。
func prettyJSON(value any, fallback string) string {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil || len(data) == 0 {
		return fallback
	}
	return string(data)
}

// safeFileName 去掉路径分隔符与控制字符，保证导出文件名在各平台都合法。
func safeFileName(value, fallback string) string {
	name := strings.TrimSpace(value)
	replacer := strings.NewReplacer(
		"\\", "-", "/", "-", ":", "-", "*", "-", "?", "-",
		"\"", "-", "<", "-", ">", "-", "|", "-",
	)
	name = replacer.Replace(name)
	name = collapseSpaces(name)
	name = strings.Trim(name, ". ")
	if name == "" {
		return fallback
	}
	return truncateRunes(name, 80)
}
