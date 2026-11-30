/**
 * 变量与环境（#7）纯函数单测。
 *
 * 覆盖展开优先级、缺失变量、非法名、字面花括号、单次展开、HTTP / gRPC 字段
 * 展开、旧数据归一化，以及 Postman Environment 与 `.env` 的导入导出。
 */
import assert from "node:assert/strict";
import test from "node:test";

import {
  VARIABLE_COUNT_LIMIT,
  VARIABLE_VALUE_LIMIT,
  activeVariables,
  activeEnvironment,
  blankVariable,
  defaultVariables,
  duplicateVariableNames,
  envFileText,
  jsonIssue,
  normalizeVariables,
  parsePostmanEnvironment,
  postmanEnvironmentJson,
  resolveGrpcTemplates,
  resolveHttpTemplates,
  resolveTemplate,
  variableNameIssue,
  variableRowsIssue,
} from "../src/lib/model.js";
import { translate } from "../src/lib/i18n.js";

function variablesFixture() {
  return {
    globals: [
      { name: "baseUrl", value: "https://global.example.com", enabled: true, secret: false },
      { name: "token", value: "global-token", enabled: true, secret: true },
      { name: "off", value: "disabled", enabled: false, secret: false },
    ],
    environments: [
      {
        id: "dev",
        name: "dev",
        variables: [
          { name: "baseUrl", value: "https://dev.example.com", enabled: true, secret: false },
          { name: "user", value: "alice", enabled: true, secret: false },
        ],
      },
      {
        id: "prod",
        name: "prod",
        variables: [{ name: "token", value: "prod-token", enabled: true, secret: true }],
      },
    ],
    activeEnvironmentId: "dev",
  };
}

// ---------------------------------------------------------------- 数据模型

test("归一化：缺失或旧数据回落到空集合，不抛错", () => {
  assert.deepEqual(defaultVariables(), { globals: [], environments: [], activeEnvironmentId: "" });
  assert.deepEqual(normalizeVariables(undefined), defaultVariables());
  assert.deepEqual(normalizeVariables({}), defaultVariables());
  assert.deepEqual(normalizeVariables({ globals: "nope", environments: 3 }), defaultVariables());
});

test("归一化：丢掉完全空白的变量行，补齐缺失字段", () => {
  const next = normalizeVariables({
    globals: [{ name: "", value: "" }, { name: " a ", value: 1 }, null, { value: "only" }],
    environments: [],
  });
  assert.equal(next.globals.length, 2);
  assert.deepEqual(next.globals[0], { name: " a ", value: "1", enabled: true, secret: false });
  assert.deepEqual(next.globals[1], { name: "", value: "only", enabled: true, secret: false });
});

test("归一化：keepBlank 保留编辑中刚新增的空白行", () => {
  const kept = normalizeVariables({ globals: [blankVariable()] }, { keepBlank: true });
  assert.equal(kept.globals.length, 1);
  assert.deepEqual(kept.globals[0], { name: "", value: "", enabled: true, secret: false });
  // 加载持久化数据时仍然清掉空白行，避免存储里堆无意义的行。
  assert.deepEqual(normalizeVariables({ globals: [blankVariable()] }).globals, []);
});

test("归一化：环境缺 id 时补一个，active 指向不存在的环境时清空", () => {
  const next = normalizeVariables({
    environments: [{ name: "dev", variables: [] }, { id: "dup", name: "a" }, { id: "dup", name: "b" }],
    activeEnvironmentId: "missing",
  });
  assert.equal(next.activeEnvironmentId, "");
  assert.equal(next.environments.length, 3);
  assert.notEqual(next.environments[1].id, next.environments[2].id);
  for (const env of next.environments) assert.ok(env.id);
  assert.equal(next.environments[0].name, "dev");
});

test("activeEnvironment：只认当前选中且真实存在的环境", () => {
  const value = variablesFixture();
  assert.equal(activeEnvironment(value)?.name, "dev");
  assert.equal(activeEnvironment({ ...value, activeEnvironmentId: "gone" }), null);
  assert.equal(activeEnvironment({ ...value, activeEnvironmentId: "" }), null);
});

// ---------------------------------------------------------------- 优先级

test("优先级：当前环境覆盖全局，禁用项不参与展开", () => {
  const map = activeVariables(variablesFixture());
  assert.equal(map.get("baseUrl"), "https://dev.example.com");
  assert.equal(map.get("token"), "global-token");
  assert.equal(map.has("off"), false);
});

test("优先级：切换环境后同名变量立即换成新值", () => {
  const value = variablesFixture();
  value.activeEnvironmentId = "prod";
  const map = activeVariables(value);
  assert.equal(map.get("token"), "prod-token");
  assert.equal(map.get("baseUrl"), "https://global.example.com");
  assert.equal(map.has("user"), false);
});

test("非法名或空名不进入展开表", () => {
  const map = activeVariables({
    globals: [
      { name: "bad name", value: "x", enabled: true },
      { name: "  ", value: "y", enabled: true },
      { name: "ok.name-1", value: "z", enabled: true },
    ],
    environments: [],
    activeEnvironmentId: "",
  });
  assert.deepEqual([...map.keys()], ["ok.name-1"]);
});

// ---------------------------------------------------------------- 展开

test("展开：{{name}} 与 {{ name }} 都认，缺失变量按首次出现顺序列出一次", () => {
  const map = activeVariables(variablesFixture());
  const result = resolveTemplate("{{baseUrl}}/a/{{ user }}?x={{missing}}&y={{missing}}&z={{token}}", map);
  assert.equal(result.text, "https://dev.example.com/a/alice?x={{missing}}&y={{missing}}&z=global-token");
  assert.deepEqual(result.missing, ["missing"]);
});

test("展开：只展开一次，变量值里的 {{...}} 不再递归", () => {
  const map = new Map([["a", "{{b}}"], ["b", "done"]]);
  assert.equal(resolveTemplate("{{a}}", map).text, "{{b}}");
});

test("展开：字面花括号、未闭合标记与空标记保持原样", () => {
  const map = new Map([["name", "v"]]);
  const cases = [
    ["{}", "{}"],
    ["{{name", "{{name"],
    ["{{}}", "{{}}"],
    ['{"a":1}', '{"a":1}'],
    ['{"nested":{"x":"{{name}}"}}', '{"nested":{"x":"v"}}'],
    ["{{bad name}}", "{{bad name}}"],
  ];
  for (const [input, expected] of cases) {
    assert.equal(resolveTemplate(input, map).text, expected, input);
  }
});

test("展开：非法名的标记不算缺失变量", () => {
  assert.deepEqual(resolveTemplate("{{bad name}} {{ok}}", new Map()).missing, ["ok"]);
});

// ---------------------------------------------------------------- HTTP / gRPC

test("HTTP：URL、query、headers 与当前正文类型展开", () => {
  const map = activeVariables(variablesFixture());
  const { http, missing } = resolveHttpTemplates(
    {
      method: "POST",
      url: "{{baseUrl}}/users",
      params: [{ name: "page", value: "{{page}}", enabled: true }],
      headers: [{ name: "Authorization", value: "Bearer {{token}}", enabled: true }],
      bodyType: "json",
      bodyText: '{"base":"{{baseUrl}}"}',
      formRows: [
        { kind: "text", name: "{{user}}", value: "{{token}}", enabled: true },
        { kind: "file", name: "upload", files: [], enabled: true },
      ],
    },
    map,
  );
  assert.equal(http.url, "https://dev.example.com/users");
  assert.equal(http.params[0].value, "{{page}}");
  assert.equal(http.headers[0].value, "Bearer global-token");
  assert.equal(http.bodyText, '{"base":"https://dev.example.com"}');
  // bodyType 是 json，表单行不会被发送，也就不展开：它的变量不该算缺失。
  assert.equal(http.formRows[0].name, "{{user}}");
  assert.equal(http.formRows[0].value, "{{token}}");
  assert.deepEqual(missing, ["page"]);
});

test("HTTP：隐藏的正文类型残留变量不阻断发送（P1-03）", () => {
  const map = activeVariables(variablesFixture());
  const cases = [
    {
      name: "none + 旧 JSON 正文",
      http: { bodyType: "none", bodyText: '{"u":"{{missingJson}}"}', formRows: [] },
      missing: [],
    },
    {
      name: "json + 旧表单行",
      http: {
        bodyType: "json",
        bodyText: '{"u":"{{baseUrl}}"}',
        formRows: [{ kind: "text", name: "old", value: "{{missingRow}}", enabled: true }],
      },
      missing: [],
    },
    {
      name: "multipart + 旧 JSON 正文",
      http: {
        bodyType: "multipart",
        bodyText: '{"u":"{{missingJson}}"}',
        formRows: [{ kind: "text", name: "field", value: "{{token}}", enabled: true }],
      },
      missing: [],
    },
    {
      name: "form + 旧 JSON 正文",
      http: {
        bodyType: "form",
        bodyText: '{"u":"{{missingJson}}"}',
        formRows: [{ kind: "text", name: "field", value: "{{missingRow}}", enabled: true }],
      },
      missing: ["missingRow"],
    },
  ];
  for (const testCase of cases) {
    const { http, missing } = resolveHttpTemplates({ url: "https://x.test/", params: [], headers: [], ...testCase.http }, map);
    assert.deepEqual(missing, testCase.missing, testCase.name);
    // 未使用的字段保持原文，切换回去时用户还能看到自己写的内容。
    if (testCase.http.bodyType === "none" || testCase.http.bodyType === "multipart") {
      assert.match(http.bodyText, /\{\{missingJson\}\}/, testCase.name);
    }
  }
});

test("HTTP：展开返回新对象，不改动入参", () => {
  const source = { url: "{{baseUrl}}/x", params: [{ name: "a", value: "{{baseUrl}}" }], headers: [], bodyText: "" };
  const copy = structuredClone(source);
  resolveHttpTemplates(source, new Map([["baseUrl", "http://h"]]));
  assert.deepEqual(source, copy);
});

test("变量把 JSON 正文改坏时，jsonIssue 必须能发现", () => {
  // 变量值里带引号会把 JSON 结构改坏；发送前要用替换后的正文再校验一次。
  const resolved = resolveTemplate('{"token":"{{token}}"}', new Map([["token", 'a"b']])).text;
  const issue = jsonIssue(resolved);
  assert.ok(issue, "替换后的 JSON 应该被判为非法");
  assert.equal(issue.line, 1);

  // 合法替换仍然通过。
  const ok = resolveTemplate('{"token":"{{token}}"}', new Map([["token", "abc"]])).text;
  assert.equal(jsonIssue(ok), null);
});

test("gRPC：target / metadata / messages 展开，缺失变量汇总", () => {
  const map = activeVariables(variablesFixture());
  const { grpc, missing } = resolveGrpcTemplates(
    {
      target: "{{grpcHost}}:50051",
      metadata: [{ name: "authorization", value: "Bearer {{token}}", enabled: true }],
      messages: ['{"user":"{{user}}"}', '{"host":"{{grpcHost}}"}'],
    },
    map,
  );
  assert.equal(grpc.target, "{{grpcHost}}:50051");
  assert.equal(grpc.metadata[0].value, "Bearer global-token");
  assert.equal(grpc.messages[0], '{"user":"alice"}');
  assert.equal(grpc.messages[1], '{"host":"{{grpcHost}}"}');
  assert.deepEqual(missing, ["grpcHost"]);
});

// ---------------------------------------------------------------- 校验

test("变量名：空名与非法字符被拒绝，合法名放行", () => {
  assert.equal(variableNameIssue(""), "empty");
  assert.equal(variableNameIssue("   "), "empty");
  assert.equal(variableNameIssue("bad name"), "invalid");
  assert.equal(variableNameIssue("bad}name"), "invalid");
  assert.equal(variableNameIssue("a.b-c_1"), null);
});

test("重复名：列出第二个及之后的名字一次", () => {
  assert.deepEqual(
    duplicateVariableNames([{ name: "a" }, { name: "b" }, { name: "a" }, { name: " a " }, { name: "a" }]),
    ["a"],
  );
});

test("上限：条数只统计有名字的行，单值按字节判断", () => {
  const rows = Array.from({ length: VARIABLE_COUNT_LIMIT + 1 }, (_, index) => ({ name: `v${index}`, value: "" }));
  assert.deepEqual(variableRowsIssue(rows), { reason: "count", limit: VARIABLE_COUNT_LIMIT });
  assert.equal(variableRowsIssue(rows.slice(0, VARIABLE_COUNT_LIMIT)), null);
  assert.equal(variableRowsIssue([...rows.slice(0, 2), { name: "", value: "" }]), null);
  // 中文按 UTF-8 计 3 字节，不能按字符数糊弄过去。
  const big = { name: "big", value: "中".repeat(Math.ceil(VARIABLE_VALUE_LIMIT / 3) + 1) };
  assert.deepEqual(variableRowsIssue([big]), { reason: "value", name: "big", limit: VARIABLE_VALUE_LIMIT });
});

// ---------------------------------------------------------------- Postman 环境

test("Postman 导入：认 key/value/enabled/type，跳过无名项", () => {
  const parsed = parsePostmanEnvironment({
    name: "Local",
    values: [
      { key: "baseUrl", value: "http://127.0.0.1:8080", enabled: true, type: "default" },
      { key: "token", value: "t", enabled: false, type: "secret" },
      { key: "", value: "x" },
      { key: "onlyKey" },
    ],
  });
  assert.equal(parsed.name, "Local");
  assert.deepEqual(parsed.variables, [
    { name: "baseUrl", value: "http://127.0.0.1:8080", enabled: true, secret: false },
    { name: "token", value: "t", enabled: false, secret: true },
    { name: "onlyKey", value: "", enabled: true, secret: false },
  ]);
});

test("Postman 导入：不是环境文件时返回 null", () => {
  assert.equal(parsePostmanEnvironment(null), null);
  assert.equal(parsePostmanEnvironment([]), null);
  assert.equal(parsePostmanEnvironment({ values: "nope" }), null);
  assert.equal(parsePostmanEnvironment({ name: "no values" }), null);
});

test("Postman 导出→导入 round-trip 一致（secret 默认跳过）", () => {
  const rows = variablesFixture().environments[0].variables;
  const exported = postmanEnvironmentJson("dev", rows);
  assert.equal(exported._postman_variable_scope, "environment");
  assert.deepEqual(
    exported.values.map((item) => item.key),
    ["baseUrl", "user"],
  );
  const parsed = parsePostmanEnvironment(exported);
  assert.equal(parsed.name, "dev");
  assert.deepEqual(
    parsed.variables,
    rows.map((row) => ({ ...row, secret: false })),
  );

  const withSecrets = postmanEnvironmentJson("dev", [{ name: "token", value: "t", secret: true }], {
    includeSecrets: true,
  });
  assert.deepEqual(withSecrets.values, [{ key: "token", value: "t", type: "secret", enabled: true }]);
});

test(".env 导出：特殊值加引号转义，secret 默认跳过", () => {
  const text = envFileText("dev", [
    { name: "plain", value: "a-b", enabled: true },
    { name: "space", value: "a b", enabled: true },
    { name: "quote", value: 'a"b', enabled: true },
    { name: "line", value: "a\nb", enabled: true },
    { name: "token", value: "secret", secret: true },
  ]);
  assert.equal(text, ['# dev', "plain=a-b", 'space="a b"', 'quote="a\\"b"', 'line="a\\nb"', ""].join("\n"));
  assert.match(envFileText("dev", [{ name: "token", value: "s", secret: true }], { includeSecrets: true }), /token=s/);
});

test("文案：变量弹窗的键在 en / zh 里都已补齐，插值可替换", () => {
  const keys = [
    "variablesTitle",
    "variablesGlobals",
    "variablesEnvironments",
    "addEnvironment",
    "addVariable",
    "variablesEmpty",
    "variableName",
    "variableValue",
    "variableSecret",
    "variableNameInvalid",
    "variableDuplicate",
    "variableCountLimit",
    "variableValueLimit",
    "variableCount",
    "environmentEmpty",
    "environmentImported",
    "apply",
    "applied",
    "environmentInUse",
    "applyEnvironment",
    "environmentApplied",
    "globalsAlwaysApplied",
    "environmentImportInvalid",
    "importLabel",
    "importEnvironmentFile",
    "exportLabel",
    "exportPostmanEnvironment",
    "exportDotEnv",
    "includeSecrets",
    "deleteEnvironment",
    "deleteEnvironmentTitle",
    "deleteEnvironmentMessage",
    "copySuffix",
    "showSecret",
    "hideSecret",
  ];
  for (const key of keys) {
    assert.notEqual(translate("en", key), key, `en 缺少 ${key}`);
    assert.notEqual(translate("zh", key), key, `zh 缺少 ${key}`);
  }
  assert.match(
    translate("zh", "deleteEnvironmentMessage", { name: "dev", count: 3 }),
    /dev.*3/,
  );
  assert.match(
    translate("en", "deleteEnvironmentMessage", { name: "dev", count: 3 }),
    /dev.*3/,
  );
});

test("blankVariable：默认启用且不是 secret", () => {
  assert.deepEqual(blankVariable(), { name: "", value: "", enabled: true, secret: false });
});
