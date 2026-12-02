/**
 * 集合导入 / 导出的前端纯函数与文案测试。
 *
 * 只覆盖 UI 侧会自己判断的部分：扩展名、提示码映射、文件名收敛、导入计划
 * 叠加快照后的归一化，以及新增文案是否 en / zh 都补齐了。
 */
import assert from "node:assert/strict";
import test from "node:test";

import {
  COLLECTION_FORMAT_KEYS,
  COLLECTION_NOTICE_KEYS,
  IMPORT_TOTAL_LIMIT,
  applySnapshot,
  collectionNoticeKey,
  exportRowShape,
  isCollectionFileName,
  isExportable,
  safeFileName,
  stripMethodPrefix,
  tokenizeTemplate,
} from "../src/lib/model.js";
import { escapeHTML, highlightTemplates } from "../src/lib/format.js";
import { translate } from "../src/lib/i18n.js";

// ---------------------------------------------------------------- 文件识别

test("扩展名：只认 json / yaml / yml，忽略大小写", () => {
  for (const name of ["a.json", "b.yaml", "c.yml", "D.JSON", "e.Yaml"]) {
    assert.equal(isCollectionFileName(name), true, name);
  }
  for (const name of ["a.txt", "b.proto", "c.json.bak", "", null, undefined]) {
    assert.equal(isCollectionFileName(name), false, String(name));
  }
});

test("文件名：去掉路径分隔符与控制字符，保留可读名称", () => {
  assert.equal(safeFileName("Team API"), "Team API");
  assert.equal(safeFileName("a/b:c*d"), "a-b-c-d");
  assert.equal(safeFileName("   "), "export");
  assert.equal(safeFileName("...hidden"), "hidden");
  assert.ok(safeFileName("x".repeat(200)).length <= 80);
});

// ---------------------------------------------------------------- 提示码

test("提示码：后端会返回的 code 都有文案映射，未知 code 有兜底", () => {
  const backendCodes = [
    "externalRef",
    "circularRef",
    "missingRef",
    "missingServer",
    "authPlaceholder",
    "unsupportedAuth",
    "unsupportedBody",
    "unsupportedHeaders",
    "refsUnresolved",
    "webhooksIgnored",
    "multipartFilesDropped",
    "folderVariablesIgnored",
    "missingCollectionVariable",
    "skippedProtocol",
    "unsupportedMethod",
    "invalidUrl",
    "duplicateOperation",
    "invalidJsonBody",
    "tooDeep",
  ];
  for (const code of backendCodes) {
    assert.ok(COLLECTION_NOTICE_KEYS[code], `${code} 缺少文案键`);
  }
  assert.equal(collectionNoticeKey("circularRef"), "noticeCircularRef");
  assert.equal(collectionNoticeKey("somethingNew"), "noticeOther");
});

test("格式标签：三种来源都有自己的文案键", () => {
  assert.deepEqual(Object.keys(COLLECTION_FORMAT_KEYS).sort(), ["openapi3", "openapi31", "postman", "swagger2"]);
});

// ---------------------------------------------------------------- 变量高亮

test("高亮分词：普通文字 / 已定义 / 缺失三段，拼回后与原文一致", () => {
  const variables = {
    globals: [{ name: "baseUrl", value: "https://example.com", enabled: true }],
    environments: [],
    activeEnvironmentId: "",
  };
  const text = "GET {{baseUrl}}/users?q={{missing}}";
  const segments = tokenizeTemplate(text, variables);
  assert.equal(segments.map((segment) => segment.text).join(""), text);
  assert.deepEqual(
    segments.map((segment) => [segment.text, segment.state || null]),
    [
      ["GET ", null],
      ["{{baseUrl}}", "defined"],
      ["/users?q=", null],
      ["{{missing}}", "missing"],
    ],
  );
});

test("高亮分词：非法名与未闭合标记保持原文且不上色", () => {
  const variables = { globals: [], environments: [], activeEnvironmentId: "" };
  for (const text of ["{{bad name}}", "{{}}", "{{unclosed", "{}", "{{ ok 1 }}x"]) {
    const segments = tokenizeTemplate(text, variables);
    assert.equal(segments.map((segment) => segment.text).join(""), text);
    assert.ok(segments.every((segment) => !segment.state), text);
  }
});

test("高亮 HTML：只包住 {{name}}，不碰转义后的标签与非法标记", () => {
  const variables = { globals: [{ name: "token", value: "x", enabled: true }], environments: [] };
  const html = highlightTemplates(escapeHTML('{"a":"{{token}}","b":"{{nope}}","c":"{{bad name}}"}'), variables);
  assert.match(html, /<span class="template-token is-defined">\{\{token\}\}<\/span>/);
  assert.match(html, /<span class="template-token is-missing">\{\{nope\}\}<\/span>/);
  assert.match(html, /\{\{bad name\}\}/);
  // 标签本身没有被正则破坏。
  assert.match(html, /^\{&quot;a&quot;:/);
});

// ---------------------------------------------------------------- 文案

test("文案：新增的集合相关键在 en / zh 里都已补齐", () => {
  const keys = [
    "exportCollection",
    "variablesMissingTooltip",
    "importCollectionTitle",
    "exportCollectionTitle",
    "importTargetFolder",
    "importConflict",
    "conflictCopy",
    "conflictSkip",
    "importConfirm",
    "collectionTooLarge",
    "collectionUnreadable",
    "collectionParseFailed",
    "collectionNoRequests",
    "collectionTooManyRequests",
    "importFailed",
    "importRequestTooLarge",
    "importTooLarge",
    "importAllSkipped",
    "importedToast",
    "importedSkippedToast",
    "importedWithEnvironment",
    "importedWithEnvironmentPartial",
    "importedButEnvironmentSkipped",
    "exportedCopied",
    "exportResultTitle",
    "exportResultSummary",
    "exportDeliverySaved",
    "exportDeliveryCopied",
    "exportSelectRequests",
    "exportSelectAll",
    "exportClearSelection",
    "exportSelectedCount",
    "expandFolder",
    "collapseFolder",
    "importExportAction",
    "exportEmpty",
    "exportReadFailed",
    "exportNothingSuitable",
    "exportResultNothing",
    "exportProtocolUnsupported",
    "exportFailed",
    "exportedToast",
    "exportedWithSkips",
    "exportFormat",
    "formatSwagger",
    "exportFileSyntax",
    "exportEnvironmentLabel",
    "collectionWarningsTitle",
    "collectionSkippedTitle",
    "collectionNoticeMore",
    "formatOpenAPI",
    "formatSwagger",
    "formatPostman",
    ...Object.values(COLLECTION_NOTICE_KEYS),
  ];
  for (const key of keys) {
    assert.notEqual(translate("en", key), key, `en 缺少 ${key}`);
    assert.notEqual(translate("zh", key), key, `zh 缺少 ${key}`);
  }
  // 插值正文要能正常替换，且带引号的文案没有把转义写坏。
  assert.equal(
    translate("en", "importRequestTooLarge", { name: "Big", size: "240 KB" }),
    '"Big" would be larger than 240 KB.',
  );
  assert.match(translate("zh", "noticeAuthPlaceholder", { detail: "bearer" }), /bearer/);
  assert.match(translate("en", "noticeMissingCollectionVariable", { detail: "baseUrl" }), /baseUrl/);
});

test("文案：导入总预算与后端、README 的口径一致", () => {
  assert.equal(IMPORT_TOTAL_LIMIT, 600 * 1024);
});

// ---------------------------------------------------------------- 计划叠加快照

test("导入计划：参数行没有 enabled 时默认启用，表单正文保留文本行", () => {
  const snapshot = applySnapshot({
    protocol: "http",
    http: {
      method: "post",
      url: "https://example.com/users",
      params: [{ name: "page", value: "2" }],
      headers: [{ name: "X-Trace", value: "1" }],
      bodyType: "form",
      bodyText: "",
      formRows: [
        { kind: "text", name: "name", value: "Ann" },
        { kind: "text", name: "empty", value: "" },
      ],
    },
  });
  assert.equal(snapshot.protocol, "http");
  assert.equal(snapshot.http.method, "POST");
  assert.deepEqual(snapshot.http.params, [{ name: "page", value: "2", enabled: true }]);
  assert.deepEqual(snapshot.http.headers, [{ name: "X-Trace", value: "1", enabled: true }]);
  assert.equal(snapshot.http.bodyType, "form");
  // 有字段名但没有值的行要保留：导入的表单字段本来就是给用户填的。
  assert.deepEqual(snapshot.http.formRows, [
    { kind: "text", name: "name", value: "Ann", files: [], enabled: true },
    { kind: "text", name: "empty", value: "", files: [], enabled: true },
  ]);
  // 导入的 HTTP 请求也带着可发送的默认超时。
  assert.ok(snapshot.http.timeoutMs > 0);
});

test("导入计划：JSON 正文与 gRPC 快照都能归一化", () => {
  const json = applySnapshot({
    protocol: "http",
    http: { method: "POST", url: "https://example.com", bodyType: "json", bodyText: '{"a":1}' },
  });
  assert.equal(json.http.bodyText, '{"a":1}');

  const grpc = applySnapshot({
    protocol: "grpc",
    grpc: { target: "127.0.0.1:50051", service: "demo.Demo", method: "Call", messages: ['{"a":1}'] },
  });
  assert.equal(grpc.protocol, "grpc");
  assert.equal(grpc.grpc.target, "127.0.0.1:50051");
  assert.deepEqual(grpc.grpc.messages, ['{"a":1}']);
});

// ---------------------------------------------------------------- 导出列表

test("stripMethodPrefix：名称里重复的动词只去掉一致的", () => {
  // 自动命名存成 "GET /download"，列表里再顶一个 GET 标签就重复了。
  assert.equal(stripMethodPrefix("GET /download", "GET"), "/download");
  assert.equal(stripMethodPrefix("get /download", "GET"), "/download");
  assert.equal(stripMethodPrefix("GET  /download", "GET"), "/download");
  // 方法与名称里的动词不一致时不能动，否则会看着像改错了方法。
  assert.equal(stripMethodPrefix("POST /download", "GET"), "POST /download");
  // 只有动词本身时保留原文。
  assert.equal(stripMethodPrefix("GET", "GET"), "GET");
  assert.equal(stripMethodPrefix("", "GET"), "");
  assert.equal(stripMethodPrefix("文件下载", "GET"), "文件下载");
});

// ---------------------------------------------------------------- 导出可选范围

test("导出只允许 HTTP：gRPC 与 WS 展示但不可勾选（P3-1）", () => {
  // 后端 build 对 protocol !== "http" 的条目一律 skippedProtocol 跳过，
  // 前端必须用同一条规则，否则会出现"已选 3 条、导出 2 条"。
  assert.equal(isExportable({ protocol: "http" }), true);
  assert.equal(isExportable({ protocol: "grpc" }), false);
  assert.equal(isExportable({ protocol: "ws" }), false);
  // 缺 protocol 的旧索引按 HTTP 处理，与 applySnapshot 的回退一致。
  assert.equal(isExportable({}), true);

  assert.deepEqual(exportRowShape({ protocol: "http", method: "post" }), {
    method: "post",
    tone: "post",
    disabled: false,
  });
  // 缺 method 的 HTTP 条目仍按 GET 展示，且可勾选。
  assert.deepEqual(exportRowShape({ protocol: "http" }), { method: "GET", tone: "get", disabled: false });

  const grpc = exportRowShape({ protocol: "grpc", method: "GET" });
  assert.equal(grpc.method, "gRPC");
  assert.equal(grpc.disabled, true);

  const ws = exportRowShape({ protocol: "ws", method: "GET" });
  assert.equal(ws.method, "WS");
  assert.equal(ws.disabled, true);
});
