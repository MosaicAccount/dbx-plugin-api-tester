/**
 * WebSocket 纯函数与快照往返的单元测试。
 *
 * 覆盖 model.js 里的协议归一化、变量展开、侧栏摘要，以及 stream.js 的结束文案。
 * 不依赖 DOM、宿主或 sidecar，node --test 直接跑。
 */
import assert from "node:assert/strict";
import test from "node:test";

import {
  ERROR_HINT_KEYS,
  applySnapshot,
  defaultWs,
  fitHistoryPayload,
  normalizeSubprotocols,
  protocolLabel,
  protocolTabLabel,
  protocolTone,
  requestMethod,
  resolveWsTemplates,
  shouldShowMethod,
  subprotocolsText,
  suggestName,
  summarize,
  toSnapshot,
  WS_MESSAGE_LIMIT,
  WS_SUBPROTOCOL_LIMIT,
  wsEnterAction,
} from "../src/lib/model.js";
import { createStreamState, wsEndKey, wsEndText } from "../src/lib/stream.js";

test("defaultWs 给出空地址、一个空请求头并跟随默认超时", () => {
  const ws = defaultWs({ httpTimeoutMs: 45000 });
  assert.equal(ws.url, "");
  assert.deepEqual(ws.subprotocols, []);
  assert.equal(ws.messageText, "");
  assert.equal(ws.timeoutMs, 45000);
  assert.equal(ws.skipTlsVerify, false);
  assert.equal(ws.headers.length, 1);
  assert.equal(ws.headers[0].name, "");
});

test("旧快照没有 ws 块时补默认值，而不是报错", () => {
  const state = applySnapshot({ protocol: "http", http: { url: "https://example.com" } });
  assert.equal(state.protocol, "http");
  assert.equal(state.ws.url, "");
  assert.deepEqual(state.ws.subprotocols, []);
});

test("ws 快照可以完整往返", () => {
  const snapshot = {
    protocol: "ws",
    ws: {
      url: "wss://example.com/chat",
      headers: [{ name: "Authorization", value: "Bearer {{token}}", enabled: true }],
      subprotocols: ["v12.stomp", "v11.stomp"],
      messageText: '{"hello":"world"}',
      timeoutMs: 15000,
      skipTlsVerify: true,
    },
  };
  const state = applySnapshot(snapshot);
  assert.equal(state.protocol, "ws");
  assert.equal(state.ws.url, "wss://example.com/chat");
  assert.deepEqual(state.ws.subprotocols, ["v12.stomp", "v11.stomp"]);
  assert.equal(state.ws.messageText, '{"hello":"world"}');
  assert.equal(state.ws.timeoutMs, 15000);
  assert.equal(state.ws.skipTlsVerify, true);

  const again = applySnapshot(toSnapshot(state));
  assert.equal(again.protocol, "ws");
  assert.equal(again.ws.url, "wss://example.com/chat");
  assert.equal(again.ws.headers[0].value, "Bearer {{token}}");
  assert.equal(again.ws.messageText, '{"hello":"world"}');
});

test("未知协议仍然回退 http", () => {
  assert.equal(applySnapshot({ protocol: "websocket" }).protocol, "http");
  assert.equal(applySnapshot({ protocol: "sse" }).protocol, "http");
});

test("协议徽标与颜色新增 WS，且不影响旧值", () => {
  assert.equal(protocolLabel("ws"), "WS");
  assert.equal(protocolTone("ws"), "ws");
  assert.equal(protocolLabel("grpc"), "GRPC");
  // 旧的 sse 值按 HTTP 显示，与迁移规则一致。
  assert.equal(protocolLabel("sse"), "HTTP");
});

test("顶部标签页把 WS 写全称，列表徽标保持短标签", () => {
  assert.equal(protocolTabLabel("ws"), "WebSocket");
  assert.equal(protocolTabLabel("grpc"), "GRPC");
  assert.equal(protocolTabLabel("http"), "HTTP");
  assert.equal(protocolLabel("ws"), "WS");
});

test("WS 侧栏不显示请求方式，摘要用 host + path", () => {
  const payload = { protocol: "ws", ws: { url: "wss://example.com/chat/room?x=1" } };
  assert.equal(requestMethod(payload), "");
  assert.equal(shouldShowMethod({ protocol: "ws", summary: "example.com/chat" }), false);
  assert.equal(summarize(payload, "untitled"), "example.com/chat/room?x=1");
  assert.equal(suggestName(payload, "untitled"), "example.com/chat/room");
});

test("WS 摘要对空地址和非法地址都不报错", () => {
  assert.equal(summarize({ protocol: "ws", ws: { url: "" } }, "untitled"), "untitled");
  assert.equal(summarize({ protocol: "ws", ws: { url: "not a url" } }, "untitled"), "not a url");
});

test("normalizeSubprotocols 切分、去重并限制数量", () => {
  assert.deepEqual(normalizeSubprotocols("v12.stomp, v11.stomp"), ["v12.stomp", "v11.stomp"]);
  assert.deepEqual(normalizeSubprotocols("v12.stomp v11.stomp ， v12.stomp"), ["v12.stomp", "v11.stomp"]);
  assert.deepEqual(normalizeSubprotocols(["a", "b", "a", "  "]), ["a", "b"]);
  const many = Array.from({ length: WS_SUBPROTOCOL_LIMIT + 5 }, (_, index) => `v${index}`);
  assert.equal(normalizeSubprotocols(many).length, WS_SUBPROTOCOL_LIMIT);
  assert.equal(subprotocolsText(["v12.stomp", "v11.stomp"]), "v12.stomp, v11.stomp");
});

test("resolveWsTemplates 展开 URL / 头 / 子协议 / 消息并报告缺失变量", () => {
  const variables = {
    globals: [
      { name: "host", value: "example.com", enabled: true },
      { name: "token", value: "abc", enabled: true },
      { name: "proto", value: "v12.stomp", enabled: true },
    ],
    environments: [],
    activeEnvironmentId: "",
  };
  const ws = {
    url: "wss://{{host}}/chat",
    headers: [{ name: "Authorization", value: "Bearer {{token}}", enabled: true }],
    subprotocols: ["{{proto}}"],
    messageText: '{"who":"{{user}}"}',
  };
  const resolved = resolveWsTemplates(ws, variables);
  assert.equal(resolved.ws.url, "wss://example.com/chat");
  assert.equal(resolved.ws.headers[0].value, "Bearer abc");
  assert.deepEqual(resolved.ws.subprotocols, ["v12.stomp"]);
  assert.equal(resolved.ws.messageText, '{"who":"{{user}}"}');
  assert.deepEqual(resolved.missing, ["user"]);
});

test("createStreamState 带上 WS 的关闭信息与握手元数据字段", () => {
  const state = createStreamState();
  assert.equal(state.close, null);
  assert.equal(state.handshake, null);
  assert.equal(state.state, "idle");
});

test("WS 结束原因映射到稳定文案 key", () => {
  assert.equal(wsEndKey("closed"), "wsEndClosed");
  assert.equal(wsEndKey("peer_closed"), "wsEndPeerClosed");
  assert.equal(wsEndKey("idle"), "wsEndIdle");
  assert.equal(wsEndKey("expired"), "wsEndExpired");
  assert.equal(wsEndKey("overflow"), "wsEndOverflow");
  assert.equal(wsEndKey("heartbeat"), "wsEndHeartbeat");
  assert.equal(wsEndKey("read_error"), "wsEndReadError");
  assert.equal(wsEndKey("something-new"), "wsEndUnknown");
});

test("wsEndText 优先按关闭码给出具体结论", () => {
  const calls = [];
  const t = (key, params) => {
    calls.push([key, params]);
    return key;
  };

  assert.equal(wsEndText(t, "closed", { code: 1000 }), "wsEndClosed");
  assert.deepEqual(calls.at(-1), ["wsEndClosed", { code: 1000 }]);

  assert.equal(wsEndText(t, "peer_closed", { code: 1001, clean: true }), "wsEndPeerClosed");
  assert.deepEqual(calls.at(-1), ["wsEndPeerClosed", { code: 1001 }]);

  assert.equal(wsEndText(t, "peer_closed", { code: 1006, clean: false }), "wsEndPeerAbnormal");
  assert.deepEqual(calls.at(-1), ["wsEndPeerAbnormal", { code: 1006 }]);

  // 1009 / 1013 有专门文案：用户看到的是"消息超限"而不是一串码。
  assert.equal(wsEndText(t, "read_error", { code: 1009 }), "wsEndMessageTooBig");
  assert.equal(wsEndText(t, "overflow", null), "wsEndOverflow");
  assert.equal(wsEndText(t, "heartbeat"), "wsEndHeartbeat");

  assert.equal(wsEndText(t, "idle", null, 180000), "wsEndIdle");
  assert.deepEqual(calls.at(-1), ["wsEndIdle", { minutes: 3, code: 0, reason: "idle" }]);
});

test("历史超限时先砍 WS 消息正文再报告截断", () => {
  const payload = {
    protocol: "ws",
    ws: { url: "wss://example.com/chat", messageText: "x".repeat(400) },
  };
  const fitted = fitHistoryPayload(payload, 200);
  assert.equal(fitted.truncated, true);
  assert.equal(fitted.payload.ws.messageText, "");
  assert.equal(fitted.payload.ws.url, "wss://example.com/chat");
});

test("protocol 错误分类有对应提示文案键", () => {
  assert.equal(ERROR_HINT_KEYS.protocol, "hintProtocol");
});

test("单条消息上限导出给界面做提前校验", () => {
  assert.equal(WS_MESSAGE_LIMIT, 1024 * 1024);
});

test("WS 地址栏回车：已连接时是重连，连接中/关闭中不响应", () => {
  // 已连接时改完地址按回车，预期是连到新地址；断开有独立按钮。
  assert.equal(wsEnterAction({ state: "open" }), "reconnect");
  assert.equal(wsEnterAction({ state: "halfClosed" }), "reconnect");
  // 空闲 / 已结束都是新建连接。
  assert.equal(wsEnterAction({ state: "idle" }), "connect");
  assert.equal(wsEnterAction({ state: "ended" }), "connect");
  assert.equal(wsEnterAction({ state: "error" }), "connect");
  assert.equal(wsEnterAction(null), "connect");
  // 连接中 / 正在关闭时按回车什么都不做，避免重复提交。
  assert.equal(wsEnterAction({ state: "connecting" }), "none");
  assert.equal(wsEnterAction({ state: "closing" }), "none");
});
