/**
 * 流式会话共享状态与 SSE 文案的单元测试。
 *
 * 只依赖 src/lib/stream.js 与 model.js 的纯函数：时间线截断规则、
 * 结束原因文案、SSE 快照往返都可以在 node --test 里直接验证。
 */
import assert from "node:assert/strict";
import test from "node:test";

import {
  applySnapshot,
  eventStreamFallbackKey,
  expectsEventStream,
  protocolLabel,
  protocolTone,
  toSnapshot,
} from "../src/lib/model.js";
import { translate } from "../src/lib/i18n.js";
import {
  STREAM_TIMELINE_LIMIT,
  appendTimeline,
  clearTimeline,
  createStreamState,
  relativeAt,
  sseEndKey,
  sseEndText,
} from "../src/lib/stream.js";

test("createStreamState 提供两条协议共用的字段", () => {
  const state = createStreamState();
  assert.equal(state.state, "idle");
  assert.deepEqual(state.timeline, []);
  assert.equal(state.dropped, 0);
  assert.equal(state.omitted, 0);
  assert.equal(state.cleared, false);
  assert.equal(state.reason, "");
  assert.equal(state.limitMs, 0);
});

test("appendTimeline 保留最近 400 条并统计被省略的数量", () => {
  const entries = Array.from({ length: STREAM_TIMELINE_LIMIT + 5 }, (_, index) => ({ type: "event", seq: index }));
  const result = appendTimeline([], entries);
  assert.equal(result.timeline.length, STREAM_TIMELINE_LIMIT);
  assert.equal(result.omitted, 5);
  assert.equal(result.timeline[0].seq, 5);
  assert.equal(result.timeline.at(-1).seq, STREAM_TIMELINE_LIMIT + 4);
});

test("appendTimeline 未超限时不改动原数组并返回 0", () => {
  const original = [{ type: "event", seq: 1 }];
  const result = appendTimeline(original, [{ type: "event", seq: 2 }]);
  assert.equal(result.omitted, 0);
  assert.equal(result.timeline.length, 2);
  assert.equal(original.length, 1);
});

test("appendTimeline 空批次不产生新数组", () => {
  const original = [{ type: "event", seq: 1 }];
  const result = appendTimeline(original, []);
  assert.equal(result.timeline, original);
});

test("clearTimeline 只清列表与省略计数，保留会话与序号水位", () => {
  const state = {
    ...createStreamState(),
    id: "s1",
    state: "open",
    inSeq: 7,
    outSeq: 3,
    dropped: 2,
    omitted: 9,
    timeline: [{ type: "in", seq: 7 }],
  };
  const next = clearTimeline(state);
  assert.deepEqual(next.timeline, []);
  assert.equal(next.omitted, 0);
  // 一次性标记：空列表先解释成「消息已清空」，新内容进来后由 store 复位。
  assert.equal(next.cleared, true);
  assert.equal(next.id, "s1");
  assert.equal(next.state, "open");
  assert.equal(next.inSeq, 7);
  assert.equal(next.outSeq, 3);
  assert.equal(next.dropped, 2);
  // 纯函数不改原对象。
  assert.equal(state.timeline.length, 1);
  assert.equal(state.cleared, false);
});

test("清空消息的文案在 en 与 zh 里都已补齐", () => {
  for (const key of ["streamClear", "streamClearHint", "streamCleared"]) {
    assert.notEqual(translate("en", key), key, `en 缺少 ${key}`);
    assert.notEqual(translate("zh", key), key, `zh 缺少 ${key}`);
  }
});

test("relativeAt 把时间差收敛到非负数", () => {
  assert.equal(relativeAt(0), 0);
  assert.equal(relativeAt(1000, 1500), 500);
  assert.equal(relativeAt(1000, 900), 0);
});

test("结束原因映射到稳定文案 key", () => {
  assert.equal(sseEndKey("eof"), "sseEndEof");
  assert.equal(sseEndKey("closed"), "sseEndClosed");
  assert.equal(sseEndKey("idle"), "sseEndIdle");
  assert.equal(sseEndKey("expired"), "sseEndExpired");
  assert.equal(sseEndKey("read_error"), "sseEndReadError");
  assert.equal(sseEndKey("something-new"), "sseEndUnknown");
});

test("idle / expired 文案带上实际时长", () => {
  const calls = [];
  const t = (key, params) => {
    calls.push([key, params]);
    return key;
  };
  assert.equal(sseEndText(t, "idle", 180000), "sseEndIdle");
  assert.deepEqual(calls.at(-1), ["sseEndIdle", { minutes: 3 }]);
  assert.equal(sseEndText(t, "expired", 1800000), "sseEndExpired");
  assert.deepEqual(calls.at(-1), ["sseEndExpired", { minutes: 30 }]);
  // 时限缺失时至少说"1 分钟"，不出现 "0 分钟没有事件"这种怪句。
  sseEndText(t, "idle", 0);
  assert.deepEqual(calls.at(-1), ["sseEndIdle", { minutes: 1 }]);
});

test("旧 SSE 快照迁移成 HTTP：配置不丢字段", () => {
  const snapshot = {
    protocol: "sse",
    http: {
      method: "post",
      url: "https://example.com/events",
      headers: [{ name: "Accept", value: "text/event-stream", enabled: true }],
      timeoutMs: 45000,
      skipTlsVerify: true,
    },
    responseTab: "headers",
  };

  const state = applySnapshot(snapshot);
  // SSE 现在是"响应被识别为事件流"，不再是独立协议；旧快照按 HTTP 加载。
  assert.equal(state.protocol, "http");
  assert.equal(state.http.method, "POST");
  assert.equal(state.http.timeoutMs, 45000);
  assert.equal(state.http.skipTlsVerify, true);

  const again = applySnapshot(toSnapshot(state));
  assert.equal(again.protocol, "http");
  assert.equal(again.http.url, "https://example.com/events");
  assert.equal(again.http.headers[0].value, "text/event-stream");
});

test("未知协议回退 http，旧快照仍可加载", () => {
  const state = applySnapshot({ protocol: "websocket", http: { url: "https://example.com" } });
  assert.equal(state.protocol, "http");
});

test("协议徽标只有 HTTP 与 gRPC，旧 sse 值按 HTTP 显示", () => {
  assert.equal(protocolLabel("http"), "HTTP");
  assert.equal(protocolLabel("grpc"), "GRPC");
  assert.equal(protocolLabel("sse"), "HTTP");
  assert.equal(protocolTone("grpc"), "grpc");
  assert.equal(protocolTone("sse"), "http");
});

// ---------------------------------------------------------------- 非事件流降级提示

test("期望事件流：Accept 头或 /sse 路径都算（P2-3）", () => {
  // 标准做法：请求侧声明 Accept。
  assert.equal(expectsEventStream({ headers: [{ name: "Accept", value: "text/event-stream" }] }), true);
  // 大小写与带参数都要认。
  assert.equal(expectsEventStream({ headers: [{ name: "accept", value: "text/event-stream; charset=utf-8" }] }), true);
  // 服务端不看 Accept 也照样回事件流的常见情况：URL 就是 /sse/*。
  assert.equal(expectsEventStream({ url: "https://example.com/sse/events" }), true);
  assert.equal(expectsEventStream({ url: "https://example.com/sse" }), true);
  assert.equal(expectsEventStream({ url: "https://example.com/sse?token=1" }), true);
  // 普通请求不该被误判。
  assert.equal(expectsEventStream({ url: "https://example.com/api/users" }), false);
  assert.equal(expectsEventStream({ url: "https://example.com/assets/main.js" }), false);
  assert.equal(expectsEventStream({}), false);
  assert.equal(expectsEventStream(null), false);
  // 被禁用的 Accept 行不算数。
  assert.equal(
    expectsEventStream({ headers: [{ name: "Accept", value: "text/event-stream", enabled: false }] }),
    false,
  );
});

test("降级提示只在「期望事件流但没拿到」时出现", () => {
  const sseRequest = { headers: [{ name: "Accept", value: "text/event-stream" }] };
  // 真的拿到事件流：不提示。
  assert.equal(eventStreamFallbackKey(sseRequest, { stream: { streamId: "sse_1" } }), "");
  // 期望事件流却回了普通响应：提示。
  assert.equal(eventStreamFallbackKey(sseRequest, { status: 200, bodyKind: "text" }), "sseFallbackHint");
  // 普通请求回普通响应：不提示。
  assert.equal(eventStreamFallbackKey({ url: "https://example.com/api" }, { status: 200 }), "");
  // 没有响应（加载中 / 出错）不提示。
  assert.equal(eventStreamFallbackKey(sseRequest, null), "");
});
