/**
 * 会话收尾回归测试（0.1.5 评审 P1-1 / P1-2 / P2-1）。
 *
 * 三处问题同源：`closeStreamOnBackend(protocol, id)` 的 `protocol` 只接受协议键
 * （`grpc|sse|ws`），但调用方传过 `streamCloseMethod()` 的返回值（已经是方法名）
 * 和 gRPC 的流方向（`server|client|bidi`）。两次查表都落空，函数在 `!method`
 * 处静默返回，sidecar 里的会话只能等空闲回收。
 *
 * 这里用假宿主记录 `invoke` 的首个参数，断言各条隐式收尾路径都发出了正确的
 * 关闭 RPC。假宿主的搭法与 store-storage.test.mjs 一致：host.js 在模块求值时
 * 捕获 `window.dbxPlugin`，所以必须在 import 之前挂上。
 */
import assert from "node:assert/strict";
import test from "node:test";

const fake = {
  calls: [],
  handler: null,
  reset() {
    this.calls = [];
    this.handler = null;
  },
};

const plugin = {
  ready: Promise.resolve(),
  locale: "en",
  capabilities: { storage: true },
  storage: {
    async get() {
      return null;
    },
    async set() {
      return true;
    },
    async delete() {},
  },
  invoke: async (method, params) => {
    fake.calls.push({ method, params });
    if (typeof fake.handler === "function") return fake.handler(method, params);
    return {};
  },
  copy: async () => {},
};

/** 最小事件目标：store 的 pagehide 清理只用到 add/removeEventListener。 */
const listeners = new Map();
globalThis.window = {
  dbxPlugin: plugin,
  addEventListener(type, handler) {
    if (!listeners.has(type)) listeners.set(type, new Set());
    listeners.get(type).add(handler);
  },
  removeEventListener(type, handler) {
    listeners.get(type)?.delete(handler);
  },
  dispatchEvent(event) {
    for (const handler of listeners.get(event.type) || []) handler(event);
    return true;
  },
};
const store = await import("../src/lib/store.js");

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
/** 收尾调用是 `void` 发出的，等一轮宏任务让它落到假宿主。 */
const settle = () => wait(20);

/** 把一条"已经在跑"的会话塞进状态，模拟用户切走前的现场。 */
function seedSession(kind, id = "stream-1") {
  store.state.update((s) => ({
    ...s,
    stream: { ...s.stream, id, kind, state: "open", startedAt: Date.now() },
  }));
}

/** 取出所有关闭类 RPC 的方法名。 */
function closeCalls() {
  return fake.calls.map((call) => call.method).filter((method) => /close$/.test(method));
}

test.beforeEach(async () => {
  await settle();
  fake.reset();
  await store.initialize();
});

test("resetStreamSession：gRPC 各流方向都发 grpc/stream/close", async () => {
  for (const kind of ["server", "client", "bidi"]) {
    fake.reset();
    seedSession(kind);
    store.resetStreamSession();
    await settle();
    assert.deepEqual(closeCalls(), ["grpc/stream/close"], `kind=${kind} 没有关闭 gRPC 会话`);
    assert.equal(fake.calls[0].params.streamId, "stream-1");
  }
});

test("resetStreamSession：SSE 与 WS 各发自己的关闭方法", async () => {
  for (const [kind, method] of [
    ["sse", "sse/stream/close"],
    ["ws", "ws/close"],
  ]) {
    fake.reset();
    seedSession(kind);
    store.resetStreamSession();
    await settle();
    assert.deepEqual(closeCalls(), [method], `kind=${kind} 没有关闭会话`);
  }
});

test("resetStreamSession：没有会话时不发任何关闭 RPC", async () => {
  seedSession("", "");
  store.resetStreamSession();
  await settle();
  assert.deepEqual(closeCalls(), []);
});

test("sendHttp 重发前关闭上一条事件流", async () => {
  seedSession("sse");
  // 让 http/send 直接失败：本用例只关心重发前的收尾。
  fake.handler = async (method) => {
    if (method === "http/send") throw new Error("boom");
    return {};
  };
  store.patchHttp({ url: "https://example.com/events" });
  await store.sendHttp();
  await settle();
  assert.ok(closeCalls().includes("sse/stream/close"), `实际发出：${closeCalls().join(",")}`);
});

test("connectGrpc 迟到分支：建流成功但用户已切走时关闭新流（P1-2）", async () => {
  let releaseOpen;
  const opened = new Promise((resolve) => {
    releaseOpen = resolve;
  });
  fake.handler = async (method) => {
    if (method === "grpc/stream/open") {
      await opened;
      return { streamId: "late-1", kind: "bidi" };
    }
    return {};
  };

  store.patchGrpc({
    target: "127.0.0.1:19091",
    service: "test.Echo",
    method: "Bidi",
    methods: [{ name: "Bidi", clientStreaming: true, serverStreaming: true }],
  });
  const connecting = store.connectGrpc();
  // 建流还没返回，用户切走了：streamGen 递增，迟到分支必须自己收尾。
  store.setGrpcMethod("B");
  releaseOpen();
  assert.equal(await connecting, false);
  await settle();

  const close = fake.calls.find((call) => call.method === "grpc/stream/close");
  assert.ok(close, `迟到分支没有关闭新流，实际发出：${fake.calls.map((c) => c.method).join(",")}`);
  assert.equal(close.params.streamId, "late-1");
});

test("pagehide 清理：gRPC 会话也发关闭（P2-1）", async () => {
  const uninstall = store.installStreamUnloadCleanup();
  try {
    for (const [kind, method] of [
      ["bidi", "grpc/stream/close"],
      ["sse", "sse/stream/close"],
      ["ws", "ws/close"],
    ]) {
      fake.reset();
      seedSession(kind);
      window.dispatchEvent({ type: "pagehide", persisted: false });
      await settle();
      assert.deepEqual(closeCalls(), [method], `kind=${kind} 在 pagehide 时没有关闭会话`);
    }
  } finally {
    uninstall();
  }
});

test("pagehide 清理：bfcache 冻结（persisted）不关会话", async () => {
  const uninstall = store.installStreamUnloadCleanup();
  try {
    seedSession("bidi");
    window.dispatchEvent({ type: "pagehide", persisted: true });
    await settle();
    assert.deepEqual(closeCalls(), []);
  } finally {
    uninstall();
  }
});
