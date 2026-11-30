/**
 * 请求地址 / 方法 / 变量预算 / `.env` 解析的单元测试。
 *
 * 对应 0.1.4 测试问题清单里的 P0-01、P0-02（前端部分）、P2-01、P2-10、P2-11、P2-12：
 * 都是纯函数或纯数据，不需要宿主与浏览器。
 */
import assert from "node:assert/strict";
import test from "node:test";

import {
  COLLECTION_NOTICE_KEYS,
  ERROR_HINT_KEYS,
  HTTP_METHODS,
  VARIABLES_BYTE_LIMIT,
  SAVE_LIMIT,
  buildRequestUrl,
  fitHistoryPayload,
  methodTokenIssue,
  normalizeMethod,
  parseEnvFile,
  variablesBudgetIssue,
  variablesByteSize,
} from "../src/lib/model.js";
import { translate } from "../src/lib/i18n.js";

// ---------------------------------------------------------------- 地址拼装

test("地址：空 host 直接判非法，不让 new URL 改写语义", () => {
  // 原 bug：`new URL("https:///v1/pets")` 会把 host 归一成 "v1"，请求发到错误主机。
  for (const raw of ["https:///v1/pets", "https://", "https:///", "http:///x", "https://   /x"]) {
    assert.equal(buildRequestUrl(raw, []), null, raw);
  }
});

test("地址：合法 URL 保留原样，参数追加到查询串", () => {
  assert.equal(buildRequestUrl("https://api.example.com/v1/pets", []), "https://api.example.com/v1/pets");
  const withParams = buildRequestUrl("https://api.example.com/search?q=1", [
    { name: "page", value: "2", enabled: true },
    { name: "skip", value: "x", enabled: false },
    { name: "", value: "y", enabled: true },
  ]);
  const parsed = new URL(withParams);
  assert.equal(parsed.searchParams.get("q"), "1");
  assert.equal(parsed.searchParams.get("page"), "2");
  assert.equal(parsed.searchParams.get("skip"), null);
});

test("地址：参数值缺失归一成空串，不发出 undefined（P2-12）", () => {
  const url = buildRequestUrl("https://api.example.com/x", [
    { name: "a", value: undefined, enabled: true },
    { name: "b", value: null, enabled: true },
  ]);
  assert.equal(new URL(url).search, "?a=&b=");
  assert.ok(!url.includes("undefined"));
});

test("地址：非 http(s) 与相对地址仍然拒绝", () => {
  for (const raw of ["ftp://example.com/x", "file:///tmp/x", "/api/pets", "", "   ", "not a url"]) {
    assert.equal(buildRequestUrl(raw, []), null, raw);
  }
});

// ---------------------------------------------------------------- 方法

test("方法：TRACE / CONNECT 在下拉列表里（P2-10）", () => {
  assert.ok(HTTP_METHODS.includes("TRACE"));
  assert.ok(HTTP_METHODS.includes("CONNECT"));
});

test("方法：自定义方法按 token 规则校验并归一成大写", () => {
  assert.equal(methodTokenIssue("propfind"), null);
  assert.equal(methodTokenIssue("M-SEARCH"), null);
  assert.equal(methodTokenIssue(""), "empty");
  assert.equal(methodTokenIssue("   "), "empty");
  // 空格、冒号、换行、超长都不合法，和后端 validHTTPMethod 保持一致。
  assert.equal(methodTokenIssue("BAD METHOD"), "invalid");
  assert.equal(methodTokenIssue("X:Y"), "invalid");
  assert.equal(methodTokenIssue("X\nY"), "invalid");
  assert.equal(methodTokenIssue("A".repeat(33)), "invalid");
  assert.equal(normalizeMethod(" propfind "), "PROPFIND");
});

// ---------------------------------------------------------------- 变量预算

test("变量预算：序列化字节数与 200 KiB 上限", () => {
  assert.equal(VARIABLES_BYTE_LIMIT, 200 * 1024);
  const small = { globals: [{ name: "a", value: "1", enabled: true, secret: false }], environments: [] };
  assert.equal(variablesBudgetIssue(small), null);
  assert.equal(variablesByteSize(small), Buffer.byteLength(JSON.stringify(small)));

  // 20 条 × 15 KiB ≈ 300 KiB：超过预算，必须在写入前被拒绝。
  const big = {
    globals: Array.from({ length: 20 }, (_, index) => ({
      name: `v${index}`,
      value: "x".repeat(15 * 1024),
      enabled: true,
      secret: false,
    })),
    environments: [],
  };
  const issue = variablesBudgetIssue(big);
  assert.ok(issue, "超预算的变量集必须报问题");
  assert.equal(issue.reason, "budget");
  assert.ok(issue.size > issue.limit);
});

test("变量预算：循环结构不会被当成合法写入", () => {
  const cyclic = { globals: [], environments: [] };
  cyclic.self = cyclic;
  assert.equal(variablesByteSize(cyclic), Infinity);
  assert.ok(variablesBudgetIssue(cyclic));
});

// ---------------------------------------------------------------- .env

test(".env 解析：注释、空行、引号、转义、等号与中文（P2-01）", () => {
  const text = [
    "# 顶部注释",
    "",
    "BASE_URL=https://api.example.com",
    "export TOKEN=abc123",
    'QUOTED="hello world"',
    'ESCAPED="line1\\nline2\\t\\"quoted\\""',
    "SINGLE='raw \\n stays'",
    "WITH_EQUALS=a=b=c",
    "CHINESE=你好",
    "COMMENTED=value # 行尾注释",
    // 引号值后面的行尾注释很常见：不能把引号和注释一起吞进值里。
    'QUOTED_COMMENT="quoted value" # 注释',
    "SINGLE_COMMENT='quoted value' # 注释",
    'HASH_IN_QUOTE="a # b" # 尾注释',
    'ESCAPED_QUOTE="say \\"hi\\"" # 注释',
    "export\tTABBED=ok",
    "INVALID NAME=skip",
    "=no-name",
    "DUP=first",
    "DUP=second",
  ].join("\n");

  const rows = parseEnvFile(text);
  const byName = Object.fromEntries(rows.map((row) => [row.name, row.value]));

  assert.equal(byName.BASE_URL, "https://api.example.com");
  assert.equal(byName.TOKEN, "abc123");
  assert.equal(byName.QUOTED, "hello world");
  assert.equal(byName.ESCAPED, 'line1\nline2\t"quoted"');
  // 单引号是字面量。
  assert.equal(byName.SINGLE, "raw \\n stays");
  assert.equal(byName.WITH_EQUALS, "a=b=c");
  assert.equal(byName.CHINESE, "你好");
  assert.equal(byName.COMMENTED, "value");
  assert.equal(byName.QUOTED_COMMENT, "quoted value");
  assert.equal(byName.SINGLE_COMMENT, "quoted value");
  assert.equal(byName.HASH_IN_QUOTE, "a # b");
  assert.equal(byName.ESCAPED_QUOTE, 'say "hi"');
  assert.equal(byName.TABBED, "ok");
  assert.ok(!("INVALID NAME" in byName));
  assert.equal(byName.DUP, "first");
  // 每一行都按"启用、非 secret"导入。
  assert.ok(rows.every((row) => row.enabled === true && row.secret === false));
});

test(".env 解析：没有 KEY=VALUE 时返回空数组", () => {
  assert.deepEqual(parseEnvFile("# only comments\n\n"), []);
  assert.deepEqual(parseEnvFile(""), []);
  assert.deepEqual(parseEnvFile("not an env file"), []);
});

// ---------------------------------------------------------------- 提示码 / 文案

test("提示码：0.1.4 新增的三个 code 都有前端文案", () => {
  for (const code of ["missingServerVariable", "missingPathVariable", "bodyIgnored"]) {
    assert.ok(COLLECTION_NOTICE_KEYS[code], `${code} 缺少文案键`);
    assert.notEqual(translate("en", COLLECTION_NOTICE_KEYS[code]), COLLECTION_NOTICE_KEYS[code]);
    assert.notEqual(translate("zh", COLLECTION_NOTICE_KEYS[code]), COLLECTION_NOTICE_KEYS[code]);
  }
});

test("错误提示：重定向超限有独立分类与 hint（P2-11）", () => {
  assert.equal(ERROR_HINT_KEYS.tooManyRedirects, "hintTooManyRedirects");
  assert.notEqual(translate("en", "hintTooManyRedirects"), "hintTooManyRedirects");
  assert.notEqual(translate("zh", "hintTooManyRedirects"), "hintTooManyRedirects");
});

test("文案：0.1.4 新增的变量 / 历史 / 导出键在 en 与 zh 里都已补齐", () => {
  const keys = [
    "variablesTooLarge",
    "variablesSaveFailed",
    "historySaveFailed",
    "historyBodyTruncated",
    "envImportInvalid",
    "importSkippedSuffix",
    "exportSecretsOmittedSuffix",
    "customMethod",
    "customMethodTitle",
    "customMethodLabel",
    "customMethodPlaceholder",
    "needHttpMethod",
    "invalidHttpMethod",
    "binaryCompressedHint",
  ];
  for (const key of keys) {
    assert.notEqual(translate("en", key), key, `en 缺少 ${key}`);
    assert.notEqual(translate("zh", key), key, `zh 缺少 ${key}`);
  }
  // 插值必须真的替换掉占位符。
  assert.match(translate("en", "variablesTooLarge", { size: "300 KB", limit: "200 KB" }), /300 KB.*200 KB/);
  assert.match(translate("zh", "importSkippedSuffix", { skipped: 3 }), /3/);
});

// ---------------------------------------------------------------- 历史记录

test("历史：正常大小原样保留，不做多余裁剪", () => {
  const payload = {
    protocol: "http",
    http: { method: "POST", url: "https://api.example.com/x", bodyType: "json", bodyText: '{"a":1}' },
    grpc: {},
  };
  const fitted = fitHistoryPayload(payload);
  assert.equal(fitted.truncated, false);
  assert.equal(fitted.payload, payload);
});

test("历史：大 body 只砍正文、保留请求摘要（P1-15）", () => {
  const payload = {
    protocol: "http",
    http: {
      method: "POST",
      url: "https://api.example.com/upload",
      params: [{ name: "page", value: "2", enabled: true }],
      headers: [{ name: "X-Trace", value: "abc", enabled: true }],
      bodyType: "json",
      bodyText: JSON.stringify({ blob: "z".repeat(300 * 1024) }),
      formRows: [{ kind: "text", name: "a", value: "b", enabled: true }],
    },
    grpc: {},
  };
  const fitted = fitHistoryPayload(payload, SAVE_LIMIT);
  // 原 bug：整条记录被静默丢弃，历史里查不到刚发出的请求。
  assert.equal(fitted.truncated, true);
  assert.equal(fitted.payload.http.bodyText, "");
  assert.deepEqual(fitted.payload.http.formRows, []);
  assert.equal(fitted.payload.http.url, payload.http.url);
  assert.equal(fitted.payload.http.method, "POST");
  assert.deepEqual(fitted.payload.http.headers, payload.http.headers);
  assert.equal(fitted.payload.historyTruncated, true);
  assert.ok(fitted.size <= SAVE_LIMIT);
});

test("历史：gRPC 大消息只清空 messages", () => {
  const payload = {
    protocol: "grpc",
    http: {},
    grpc: {
      target: "127.0.0.1:50051",
      service: "demo.Demo",
      method: "Call",
      messages: [JSON.stringify({ blob: "q".repeat(300 * 1024) })],
    },
  };
  const fitted = fitHistoryPayload(payload, SAVE_LIMIT);
  assert.equal(fitted.truncated, true);
  assert.deepEqual(fitted.payload.grpc.messages, []);
  assert.equal(fitted.payload.grpc.service, "demo.Demo");
  assert.equal(fitted.payload.grpc.target, "127.0.0.1:50051");
});
