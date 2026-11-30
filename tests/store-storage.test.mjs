/**
 * store 层的存储行为回归测试（P0-01）。
 *
 * 用假宿主注入一份内存存储，验证两件事：
 * - 超出单值预算的变量修改被**拒绝**，界面状态与存储保持一致；
 * - 存储写入失败时内存态**回滚**并给出提示，不出现"界面有、重载后没有"。
 *
 * 说明：store.js 通过 `window.dbxPlugin` 探测宿主，且 host.js 在**模块求值时**就
 * 捕获了 plugin。所以这里在 import 之前挂一次假宿主，之后每个用例只重置假宿主的
 * 数据与写入上限，再调用 initialize() 重新水合状态——不能靠 query 串重新 import，
 * 那样 store 会换新实例、host.js 却仍是第一次捕获的那个宿主。
 */
import assert from "node:assert/strict";
import test from "node:test";
import { get } from "svelte/store";

import { VARIABLES_BYTE_LIMIT, normalizeVariables, variablesByteSize } from "../src/lib/model.js";

/** 假宿主存储：数据、写入记录与"超过多少字节就失败"都可随用例重置。 */
const fake = {
  data: new Map(),
  writes: [],
  failAbove: Infinity,
  handler: null,
  reset(failAbove = Infinity) {
    this.data.clear();
    this.writes = [];
    this.failAbove = failAbove;
    this.handler = null;
  },
};

const plugin = {
  ready: Promise.resolve(),
  locale: "en",
  capabilities: { storage: true },
  storage: {
    async get(key) {
      return fake.data.has(key) ? structuredClone(fake.data.get(key)) : null;
    },
    async set(key, value) {
      const size = Buffer.byteLength(JSON.stringify(value ?? null));
      fake.writes.push({ key, size });
      if (size > fake.failAbove) throw new Error("storage rejected the write");
      fake.data.set(key, structuredClone(value));
      return true;
    },
    async delete(key) {
      fake.data.delete(key);
    },
  },
  invoke: async (method, params) => {
    if (typeof fake.handler === "function") return fake.handler(method, params);
    throw new Error(`the fake host has no sidecar (${method})`);
  },
  copy: async () => {},
};

globalThis.window = { dbxPlugin: plugin };
const store = await import("../src/lib/store.js");

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
/** 变量写入去抖 250ms；留出余量等它落盘/回滚。 */
const settle = () => wait(500);

/** 每个用例开始前重置宿主机量与提示，再重新水合。 */
async function resetStore(failAbove = Infinity) {
  await settle();
  fake.reset(failAbove);
  store.dismissToast();
  await store.initialize();
}

test("变量预算：超出 200 KiB 的修改被拒绝，界面与存储保持一致", async () => {
  await resetStore();
  const environmentId = store.addEnvironment("Big");

  // 16 条 × 15 KiB ≈ 240 KiB，必然越过预算（200 KiB）。
  for (let index = 0; index < 16; index += 1) {
    store.addVariable(environmentId);
    const rows = store.current().variables.environments.find((env) => env.id === environmentId).variables;
    store.patchVariable(environmentId, rows.length - 1, { name: `v${index}`, value: "x".repeat(15 * 1024) });
  }
  await settle();

  const variables = store.current().variables;
  assert.ok(
    variablesByteSize(variables) <= VARIABLES_BYTE_LIMIT,
    `内存态不能超过预算：${variablesByteSize(variables)} > ${VARIABLES_BYTE_LIMIT}`,
  );
  // 内存态与持久态必须一致：重载后不该少变量（空白行在加载时会被清理，按同规则比较）。
  await store.initialize();
  assert.deepEqual(normalizeVariables(store.current().variables), normalizeVariables(variables));
  // 并且确实提示了"没保存"。
  const toast = get(store.toast);
  assert.ok(toast, "超预算必须给出提示");
  assert.match(toast.message, /storage budget/i);
});

test("变量写入失败：内存态回滚到最后一次成功，并提示原因", async () => {
  // 允许第一份小变量写进去，之后的大写入会被宿主拒绝。
  await resetStore(2048);
  store.addVariable("global");
  store.patchVariable("global", 0, { name: "small", value: "ok" });
  await settle();

  const saved = store.current().variables;
  assert.equal(saved.globals.length, 1);
  assert.equal(saved.globals[0].name, "small");
  store.dismissToast();

  // 3 KiB 的值本身在单值上限内、整份也在 200 KiB 预算内，但模拟的宿主写不进去。
  store.addVariable("global");
  store.patchVariable("global", 1, { name: "big", value: "y".repeat(3000) });
  await settle();

  const after = store.current().variables;
  assert.deepEqual(after, saved, "写入失败必须回滚，不能留下只存在于界面的变量");
  assert.deepEqual(fake.data.get("variables"), saved, "持久态应仍是最后一次成功的那份");
  const toast = get(store.toast);
  assert.ok(toast, "写入失败必须可见");
  assert.match(toast.message, /could not be saved/i);
});

test("变量正常增删改后重新载入，数据完整", async () => {
  await resetStore();
  const environmentId = store.addEnvironment("Dev");

  store.addVariable(environmentId);
  store.patchVariable(environmentId, 0, { name: "baseUrl", value: "https://dev.example.com" });
  store.addVariable(environmentId);
  store.patchVariable(environmentId, 1, { name: "token", value: "abc" });
  store.addVariable("global");
  store.patchVariable("global", 0, { name: "shared", value: "1" });
  await settle();

  const before = normalizeVariables(store.current().variables);
  await store.initialize();
  assert.deepEqual(normalizeVariables(store.current().variables), before);
  assert.equal(store.current().variables.globals[0].name, "shared");
  assert.equal(store.current().variables.environments[0].name, "Dev");
  assert.equal(store.current().variables.environments[0].variables[1].value, "abc");
});

test("导入：空目录会建出来，变量标记保留，跳过条数不被环境提示覆盖（P1-13 / P2-09 / P2-07）", async () => {
  await resetStore();

  const plan = {
    format: "postman",
    title: "Imported API",
    folders: ["Empty", "Users"],
    requests: [
      {
        name: "List users",
        folder: "Users",
        protocol: "http",
        http: { method: "GET", url: "https://api.example.com/users", bodyType: "none" },
      },
    ],
    variables: [
      { name: "baseUrl", value: "https://api.example.com" },
      { name: "legacy", value: "old", disabled: true },
      { name: "token", value: "s3cret", secret: true },
    ],
  };
  fake.handler = async (method) => {
    assert.equal(method, "collection/parse");
    return { plan };
  };

  assert.equal(await store.parseCollectionFile({ name: "c.json", content: "{}" }), true);
  assert.equal(await store.applyImportPlan({ conflict: "copy" }), true);

  // 空目录也要出现在侧栏：预览里列了 2 个目录，导入后不能只剩 1 个。
  const folders = store.listFolders();
  assert.ok(folders.includes("Empty"), `缺空目录：${folders.join(",")}`);
  assert.ok(folders.includes("Users"));

  // 集合变量的 disabled / secret 标记要落到新环境里。
  const environment = store.current().variables.environments[0];
  assert.equal(environment.name, "Imported API");
  const rows = Object.fromEntries(environment.variables.map((row) => [row.name, row]));
  assert.equal(rows.legacy.enabled, false);
  assert.equal(rows.token.secret, true);
  assert.equal(rows.baseUrl.enabled, true);

  // 再导入一份"一条重名 + 一条新请求"的计划：跳过条数必须和环境提示合成一句，
  // 否则用户只看到"建了环境"，不知道还有请求被跳过。
  const secondPlan = {
    ...plan,
    requests: [
      plan.requests[0],
      {
        name: "Get user",
        folder: "Users",
        protocol: "http",
        http: { method: "GET", url: "https://api.example.com/users/1", bodyType: "none" },
      },
    ],
  };
  fake.handler = async (method) => {
    assert.equal(method, "collection/parse");
    return { plan: secondPlan };
  };
  assert.equal(await store.parseCollectionFile({ name: "c.json", content: "{}" }), true);
  assert.equal(await store.applyImportPlan({ conflict: "skip" }), true);
  const toast = get(store.toast);
  assert.ok(toast, "导入后必须有提示");
  assert.match(toast.message, /Imported 1 request/i);
  assert.match(toast.message, /Skipped 1 duplicate/i);
});
