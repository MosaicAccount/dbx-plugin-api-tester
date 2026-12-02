/**
 * 流式会话的共享状态与纯函数。
 *
 * gRPC 交互式流、SSE 与 WebSocket 共用：状态形状、时间线截断、相对时间、
 * 结束原因文案只保留一份。这里不碰 DOM、不碰宿主，能被 tests/ 直接测。
 */

/** 时间线最多保留的条目数；现在还会按字节上限收一次（见 appendTimeline）。 */
export const STREAM_TIMELINE_LIMIT = 400;

export function createStreamState() {
  return {
    id: "",
    kind: "", // server | client | bidi | sse | ws
    // closing 只有 WS 会用：已经发出 close 帧、还在等对端 echo 的中间态。
    state: "idle", // idle | connecting | open | closing | halfClosed | ended | error
    outSeq: 0,
    inSeq: 0,
    /** 消息下标 → 该消息实际发出的 outSeq。 */
    sent: {},
    timeline: [],
    /** sidecar 队列溢出丢掉的事件数（没送到界面）。 */
    dropped: 0,
    /** 界面时间线因上限裁掉的条数（送到了但没留住）。 */
    omitted: 0,
    /**
     * 用户刚清空过时间线，且之后还没有新内容。
     *
     * 只用来把空态文案换成「消息已清空」：一旦有消息或状态行进来就复位，
     * 提示不会跟着列表一直挂着。
     */
    cleared: false,
    busy: null, // send | finish | close
    receiving: false,
    startedAt: 0,
    /** 半关闭后开始等待回复的时刻；用来在界面上显示已经等了多久。 */
    waitingSince: 0,
    error: null,
    status: null,
    /** 结束原因码：eof | closed | idle | expired | read_error。 */
    reason: "",
    /** idle / expired 的实际时限，文案据此生成。 */
    limitMs: 0,
    /** 对端关闭码与原因（WS 用）：{ code, reason, clean }。 */
    close: null,
    /** WS 握手元数据：{ status, statusText, headers, subprotocol, extensions, url, elapsedMs }。 */
    handshake: null,
    /** gRPC 流式调用的响应 header / trailer，终态时由 wait 返回一次。 */
    metadata: [],
    trailers: [],
  };
}

/**
 * 把一批新条目并入时间线，并按条数裁剪最旧的部分。
 *
 * 返回被裁掉的条数而不是直接丢弃：界面要告诉用户"更早的 N 条已省略"，
 * 否则长连接里翻不到开头时，用户会以为服务端只发了这些。
 */
export function appendTimeline(timeline, entries, limit = STREAM_TIMELINE_LIMIT) {
  if (!entries.length) return { timeline, omitted: 0 };
  const next = [...timeline, ...entries];
  const omitted = Math.max(0, next.length - limit);
  return { timeline: omitted ? next.slice(omitted) : next, omitted };
}

/**
 * 清空界面时间线，保留会话本身。
 *
 * 只清"已经显示出来的这一份"：会话、序号水位、丢弃计数都不动，之后到达的消息继续追加。
 * cleared 是一个一次性标记，只负责把空列表的文案换成「消息已清空」；任何新内容进来
 * 都会把它复位（见 store 里的追加路径），提示不会一直挂在列表顶部。
 */
export function clearTimeline(state) {
  return { ...state, timeline: [], omitted: 0, cleared: true };
}

/** 相对会话开始时刻的毫秒数；界面统一显示这个，不用自己算。 */
export function relativeAt(startedAt, now = Date.now()) {
  return startedAt ? Math.max(0, now - startedAt) : 0;
}

/** 结束原因对应的 i18n key。sidecar 只回原因码，文案永远在前端。 */
const SSE_END_KEYS = {
  eof: "sseEndEof",
  closed: "sseEndClosed",
  idle: "sseEndIdle",
  expired: "sseEndExpired",
  read_error: "sseEndReadError",
};

export function sseEndKey(reason) {
  return SSE_END_KEYS[reason] || "sseEndUnknown";
}

/** 结束行的文案：idle / expired 会把实际时限带进句子。 */
export function sseEndText(t, reason, limitMs = 0) {
  const minutes = Math.max(1, Math.round((Number(limitMs) || 0) / 60000));
  return t(sseEndKey(reason), { minutes });
}

/** WebSocket 结束原因对应的 i18n key（与 backend/internal/wstool 的原因码一一对应）。 */
const WS_END_KEYS = {
  closed: "wsEndClosed",
  peer_closed: "wsEndPeerClosed",
  idle: "wsEndIdle",
  expired: "wsEndExpired",
  overflow: "wsEndOverflow",
  heartbeat: "wsEndHeartbeat",
  read_error: "wsEndReadError",
};

export function wsEndKey(reason) {
  return WS_END_KEYS[reason] || "wsEndUnknown";
}

/**
 * WebSocket 结束行文案。
 *
 * 关闭码比原因码更能解释"为什么断"，所以优先按关闭码给出具体结论：
 * 1009 = 单条消息超限、1013 = 界面取不过来、1006 = 没收到关闭帧的异常断开。
 * 其余情况才回落到原因码。
 */
export function wsEndText(t, reason, close = null, limitMs = 0) {
  const code = Number(close?.code) || 0;
  const minutes = Math.max(1, Math.round((Number(limitMs) || 0) / 60000));
  if (code === 1009) return t("wsEndMessageTooBig");
  if (code === 1013 || reason === "overflow") return t("wsEndOverflow");
  if (reason === "peer_closed") {
    if (code === 1000 || code === 1001) return t("wsEndPeerClosed", { code });
    return t("wsEndPeerAbnormal", { code: code || 1006 });
  }
  if (reason === "closed") return t("wsEndClosed", { code: code || 1000 });
  return t(wsEndKey(reason), { minutes, code, reason });
}
