/**
 * 流式会话的共享状态与纯函数。
 *
 * gRPC 交互式流与 SSE 共用：状态形状、时间线截断、相对时间只保留一份。
 * 这里不碰 DOM、不碰宿主，能被 tests/ 直接测。
 */

/** 时间线最多保留的条目数；现在还会按字节上限收一次（见 appendTimeline）。 */
export const STREAM_TIMELINE_LIMIT = 400;

export function createStreamState() {
  return {
    id: "",
    kind: "", // server | client | bidi | sse
    state: "idle", // idle | connecting | open | halfClosed | ended | error
    outSeq: 0,
    inSeq: 0,
    /** 消息下标 → 该消息实际发出的 outSeq。 */
    sent: {},
    timeline: [],
    /** sidecar 队列溢出丢掉的事件数（没送到界面）。 */
    dropped: 0,
    /** 界面时间线因上限裁掉的条数（送到了但没留住）。 */
    omitted: 0,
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
