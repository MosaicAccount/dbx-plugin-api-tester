<script>
  /**
   * 流式会话时间线：gRPC 交互式流与 HTTP 事件流共用。
   *
   * 只负责渲染；结束原因（reason）由后端给码、这里选文案。SSE 的 status 行
   * 必须说清"为什么停了"，这是调试工具和裸终端最大的差别。
   */
  import { highlightJSON, prettyJSON } from "../lib/format.js";
  import { formatBytes } from "../lib/model.js";
  import { sseEndText, wsEndText } from "../lib/stream.js";

  let { t, stream = null, onclear = null } = $props();

  const isSse = $derived(stream?.kind === "sse");
  const isWs = $derived(stream?.kind === "ws");
  const timeline = $derived(Array.isArray(stream?.timeline) ? stream.timeline : []);
  /** 清空过且之后还没有新内容：空列表用「消息已清空」解释，而不是"还没开始"。 */
  const clearedEmpty = $derived(Boolean(stream?.cleared) && timeline.length === 0);
  const tone = $derived(stream?.state === "error" ? "err" : stream?.state === "ended" ? "done" : "live");

  const stateLabel = $derived.by(() => {
    switch (stream?.state) {
      case "connecting":
        // WS 的「连接中 / 已连接」只在这里出现一次：请求行不再重复一个徽标。
        return isWs ? t("wsStateConnecting") : t("connecting");
      case "open":
        if (isSse) return t("sseReceiving");
        if (isWs) return t("wsStateOpen");
        return stream?.kind === "server" ? t("streamReceiving") : t("streamOpen");
      case "closing":
        // WS 独有：关闭帧已发出、正在等对端 echo。
        return t("wsStateClosing");
      case "halfClosed":
        return stream?.kind === "client" ? t("streamWaitingReply") : t("streamHalfClosed");
      case "ended":
        // 状态栏只放一个短词：完整原因（关闭码、空闲时长）在时间线末尾的收尾行里，
        // 这里再写一整句会把状态栏撑成两行，反而看不清"现在是什么状态"。
        if (isWs) return t("wsStateEnded");
        return isSse && stream?.reason ? sseEndText(t, stream.reason, stream.limitMs) : t("streamEnded");
      case "error":
        return isWs ? t("wsStateError") : t("streamError");
      default:
        return "";
    }
  });

  /** 状态栏里的紧凑补充信息：WS 结束时只放关闭码，完整解释留给收尾行。 */
  const stateDetail = $derived.by(() => {
    if (!isWs || stream?.state !== "ended") return "";
    const code = Number(stream?.close?.code) || 0;
    return code ? String(code) : "";
  });

  const counts = $derived.by(() => {
    if (isSse) return stream?.inSeq ? t("sseEventCount", { count: stream.inSeq }) : "";
    if (isWs) {
      const received = Number(stream?.inSeq) || 0;
      const sent = Number(stream?.outSeq) || 0;
      if (sent && received) return t("streamCounts", { sent, received });
      if (sent) return t("streamSentCount", { count: sent });
      if (received) return t("streamReceivedCount", { count: received });
      return "";
    }
    const sent = Number(stream?.outSeq) || 0;
    const received = Number(stream?.inSeq) || 0;
    if (stream?.kind === "server") return received ? t("streamReceivedCount", { count: received }) : "";
    if (sent && received) return t("streamCounts", { sent, received });
    if (sent) return t("streamSentCount", { count: sent });
    if (received) return t("streamReceivedCount", { count: received });
    return "";
  });

  // 相对会话开始的时间：1 秒以内用毫秒，之后用秒并保留一位小数。
  function formatAt(ms) {
    const value = Number(ms) || 0;
    if (value <= 0) return "";
    if (value < 1000) return `${value} ms`;
    return `${(value / 1000).toFixed(value < 10000 ? 1 : 0)} s`;
  }

  /** 正文高亮缓存：条目对象引用稳定，按对象缓存即可。 */
  const bodyCache = new Map();
  const HIGHLIGHT_LIMIT = 200000;

  function bodyHTML(entry) {
    if (bodyCache.has(entry)) return bodyCache.get(entry);
    const text = String(entry.text ?? "");
    let html = null;
    if (text && text.length <= HIGHLIGHT_LIMIT) {
      try {
        html = highlightJSON(prettyJSON(text));
      } catch {
        html = null;
      }
    }
    if (bodyCache.size > 800) bodyCache.clear();
    bodyCache.set(entry, html);
    return html;
  }

  function entryTag(entry) {
    if (entry.type === "event") return String(entry.event || "message");
    return entry.type === "out" ? t("sendMessage") : t("streamReceived");
  }
</script>

<div class="timeline" role="log" aria-live="polite" aria-label={t("response")}>
  <!--
    状态栏只放一行：主状态 + 关闭码 + 计数。
    协商到的子协议不在这里重复：「响应头」页已经逐条列出
    Sec-WebSocket-Protocol 原文，状态栏再放一份只会挤占宽度。
  -->
  <div class="timeline-head">
    <span class="timeline-dot" data-tone={tone} aria-hidden="true"></span>
    <span class="timeline-state" data-tone={tone}>{stateLabel}</span>
    {#if stateDetail}
      <span class="timeline-code" title={t("wsCloseCode")}>{stateDetail}</span>
    {/if}
    {#if counts}
      <span class="timeline-sep" aria-hidden="true">·</span>
      <span class="timeline-counts">{counts}</span>
    {/if}
    <span class="grow"></span>
    {#if stream?.state === "halfClosed" && stream?.waitingSince}
      <span class="timeline-wait">{t("streamWaitedSeconds", { seconds: Math.max(0, Math.round((Date.now() - stream.waitingSince) / 1000)) })}</span>
    {/if}
    {#if stream?.dropped > 0}
      <span class="pill pill--warn">
        {isSse ? t("sseDroppedNote", { count: stream.dropped }) : t("streamDropped", { count: stream.dropped })}
      </span>
    {/if}
    {#if onclear}
      <!--
        清空放在状态栏最右：长连接里消息越堆越多，最新的一条会被顶到看不见的地方，
        而"清空"正是把视线拉回底部的动作。会话本身不断开，之后的消息照常追加。
      -->
      <button
        class="timeline-clear"
        type="button"
        aria-label={t("streamClear")}
        title={t("streamClearHint")}
        disabled={timeline.length === 0}
        onclick={() => onclear()}
      >
        <svg viewBox="0 0 14 14" width="12" height="12" fill="none" aria-hidden="true">
          <path
            d="M2.6 4.1h8.8M5.6 4.1V2.9c0-.3.2-.5.5-.5h1.8c.3 0 .5.2.5.5v1.2M4 4.1l.5 7c0 .3.3.5.6.5h3.8c.3 0 .6-.2.6-.5l.5-7"
            stroke="currentColor"
            stroke-width="1.3"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
        <span>{t("streamClear")}</span>
      </button>
    {/if}
  </div>

  {#if stream?.omitted > 0}
    <!-- 界面时间线有上限：裁掉的部分必须说出来，否则用户会以为服务端只发了这些。 -->
    <p class="timeline-omitted">{t("streamOmitted", { count: stream.omitted })}</p>
  {/if}

  {#if timeline.length === 0}
    <p class="timeline-empty">
      {#if clearedEmpty}
        <!-- 刚清空、还没新消息：解释"为什么是空的"，而不是让人以为会话没连上。 -->
        {t("streamCleared")}
      {:else if isWs}
        {stream?.state === "open" ? t("wsWaitingPush") : t("wsNotConnected")}
      {:else}
        {isSse ? t("sseWaitingEvents") : stream?.kind === "server" ? t("streamWaitingPush") : t("streamNoMessages")}
      {/if}
    </p>
  {:else}
    <ol class="timeline-list">
      {#each timeline as entry, index (index)}
        <li class="tl-item" data-type={entry.type}>
          {#if entry.type === "note"}
            <div class="tl-note">{entry.text}</div>
          {:else if entry.type === "status"}
            <div class="tl-final" data-ok={String(entry.ok !== false)}>
              <div class="tl-final-head">
                <span class="tl-tag" data-type={entry.ok !== false ? "status" : "error"}>
                  {isSse ? t("sseStreamEnded") : entry.ok ? t("streamStatusOk") : t("streamStatusFailed")}
                </span>
                <span class="tl-final-code">
                  {#if isSse}
                    {sseEndText(t, entry.reason, entry.limitMs)}
                  {:else if isWs}
                    {wsEndText(t, entry.reason, entry.close, entry.limitMs)}
                  {:else}
                    {entry.status?.name || "status"}
                  {/if}
                </span>
                <span class="grow"></span>
                {#if entry.at}<span class="tl-time">{formatAt(entry.at)}</span>{/if}
              </div>
              {#if entry.message}<p class="tl-final-msg">{entry.message}</p>{/if}
              {#if isSse && stream?.dropped > 0}
                <p class="tl-final-msg">{t("sseDroppedNote", { count: stream.dropped })}</p>
              {/if}
            </div>
          {:else if entry.type === "event"}
            <div class="tl-card" data-type="event">
              <div class="tl-head">
                <span class="tl-tag" data-type="event">{entryTag(entry)}</span>
                <span class="tl-seq">#{entry.seq}</span>
                {#if entry.id}<span class="tl-meta">id={entry.id}</span>{/if}
                {#if entry.retry >= 0}<span class="tl-meta">retry={entry.retry} ms</span>{/if}
                <span class="grow"></span>
                {#if entry.bytes > 0}<span class="tl-meta">{formatBytes(entry.bytes)}</span>{/if}
                {#if entry.truncated}<span class="tl-warn">{t("sseEventTruncated")}</span>{/if}
                {#if entry.at}<span class="tl-time">{formatAt(entry.at)}</span>{/if}
              </div>
              {#if entry.text}
                {@const html = bodyHTML(entry)}
                {#if html}
                  <pre class="tl-code">{@html html}</pre>
                {:else}
                  <pre class="tl-code is-plain">{entry.text}</pre>
                {/if}
              {:else}
                <p class="tl-empty-data">{t("sseEmptyData")}</p>
              {/if}
            </div>
          {:else}
            <div class="tl-card" data-type={entry.type}>
              <div class="tl-head">
                <span class="tl-tag" data-type={entry.type}>{entryTag(entry)}</span>
                <span class="tl-seq">{entry.seq ? `#${entry.seq}` : ""}</span>
                {#if entry.kind === "binary"}
                  <span class="tl-meta">{t("wsBinaryTag")}</span>
                {/if}
                {#if entry.pending}
                  <span class="tl-warn">{t("wsSending")}</span>
                {/if}
                <span class="grow"></span>
                {#if entry.bytes > 0}<span class="tl-meta">{formatBytes(entry.bytes)}</span>{/if}
                {#if entry.at}<span class="tl-time">{formatAt(entry.at)}</span>{/if}
              </div>
              {#if entry.kind === "binary"}
                <!-- v1 只展示大小：把二进制帧塞进 JSON-RPC 桥会把内存和延迟一起放大。 -->
                <p class="tl-empty-data">{t("wsBinaryMessage", { size: formatBytes(entry.bytes) })}</p>
              {:else if entry.text}
                {@const html = bodyHTML(entry)}
                {#if html}
                  <pre class="tl-code">{@html html}</pre>
                {:else}
                  <pre class="tl-code is-plain">{entry.text}</pre>
                {/if}
              {/if}
            </div>
          {/if}
        </li>
      {/each}
    </ol>
  {/if}
</div>

<style>
  /* 会话时间线：一条消息一张卡片，和一元响应的代码块保持同一套观感。 */
  .timeline {
    display: flex;
    flex-direction: column;
    gap: 10px;
    height: 100%;
    padding: 12px 14px 16px;
    overflow: auto;
  }

  .timeline-head {
    position: sticky;
    top: -12px;
    z-index: 1;
    display: flex;
    align-items: center;
    gap: 8px;
    margin: -12px -14px 0;
    padding: 10px 14px;
    background: var(--panel);
    border-bottom: 1px solid var(--border);
    font-size: 11.5px;
    color: var(--muted);
  }

  .timeline-dot {
    width: 7px;
    height: 7px;
    flex: none;
    border-radius: 50%;
    background: var(--muted);
  }

  .timeline-dot[data-tone="live"] {
    background: var(--success);
    box-shadow: 0 0 0 3px color-mix(in srgb, var(--success) 18%, transparent);
  }

  .timeline-dot[data-tone="err"] {
    background: var(--danger);
  }

  @media (prefers-reduced-motion: no-preference) {
    .timeline-dot[data-tone="live"] {
      animation: tl-pulse 2.4s ease-in-out infinite;
    }

    @keyframes tl-pulse {
      0%,
      100% {
        opacity: 1;
      }
      50% {
        opacity: 0.4;
      }
    }
  }

  .timeline-state {
    flex: none;
    font-weight: 600;
    color: var(--fg);
    white-space: nowrap;
  }

  .timeline-state[data-tone="err"] {
    color: var(--danger);
  }

  /* 关闭码跟在状态后面，等宽数字 + 弱化底色，读起来像「已断开 1000」而不是另一个标签。 */
  .timeline-code {
    flex: none;
    padding: 0 5px;
    border-radius: 4px;
    background: color-mix(in srgb, var(--fg) 7%, transparent);
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-variant-numeric: tabular-nums;
    color: var(--muted);
  }

  /* 次要信息用「·」分隔的纯文本：不再各占一个描边胶囊，状态栏保持单行。 */
  .timeline-sep {
    flex: none;
    color: color-mix(in srgb, var(--muted) 55%, transparent);
  }

  .timeline-counts {
    flex: none;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }

  .timeline-wait {
    font-variant-numeric: tabular-nums;
  }

  /*
   * 清空按钮：状态栏里唯一的可点元素，所以给它一个明确的边框，
   * 但保持和状态文字同一档字号——它是个工具，不该抢走"现在是什么状态"的注意力。
   */
  .timeline-clear {
    display: inline-flex;
    flex: none;
    align-items: center;
    gap: 5px;
    height: 22px;
    padding: 0 8px;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: color-mix(in srgb, var(--fg) 4%, transparent);
    color: var(--muted);
    font-family: inherit;
    font-size: 11px;
    font-weight: 600;
    white-space: nowrap;
    cursor: pointer;
    transition:
      color 0.12s ease,
      border-color 0.12s ease,
      background-color 0.12s ease;
  }

  .timeline-clear:hover:not(:disabled) {
    border-color: color-mix(in srgb, var(--fg) 24%, transparent);
    background: color-mix(in srgb, var(--fg) 7%, transparent);
    color: var(--fg);
  }

  .timeline-clear:focus-visible {
    outline: none;
    border-color: var(--primary);
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--primary) 22%, transparent);
  }

  .timeline-clear:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }

  .timeline-clear svg {
    flex: none;
  }

  .timeline-omitted {
    margin: 0;
    padding: 6px 0 0;
    color: var(--muted);
    font-size: 10.5px;
    text-align: center;
  }

  .timeline-empty {
    margin: 0;
    padding: 14px 4px;
    color: var(--muted);
    font-size: 12px;
  }

  .timeline-list {
    display: flex;
    flex-direction: column;
    gap: 10px;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .tl-item {
    margin: 0;
  }

  /* 方向靠左侧细条 + 标签色区分，扫视时不用读文字。 */
  .tl-card {
    border: 1px solid var(--border);
    border-left: 3px solid var(--border);
    border-radius: 8px;
    background: color-mix(in srgb, var(--fg) 3%, var(--panel));
    overflow: hidden;
  }

  .tl-card[data-type="out"] {
    border-left-color: var(--primary);
  }

  .tl-card[data-type="in"] {
    border-left-color: var(--success);
  }

  .tl-card[data-type="error"] {
    border-left-color: var(--danger);
  }

  .tl-card[data-type="event"] {
    border-left-color: var(--primary);
  }

  .tl-head {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 10px;
    border-bottom: 1px solid color-mix(in srgb, var(--border) 60%, transparent);
    font-size: 11px;
    color: var(--muted);
  }

  /* 标签/序号/耗时都是单行短内容：禁止被长正文挤窄，否则中文标签会竖排成「状/态」。 */
  .tl-tag {
    flex: none;
    padding: 1px 6px;
    border-radius: 4px;
    font-size: 10px;
    font-weight: 700;
    letter-spacing: 0.04em;
    text-transform: uppercase;
    white-space: nowrap;
    color: var(--primary);
    background: color-mix(in srgb, var(--primary) 12%, transparent);
  }

  .tl-tag[data-type="in"] {
    color: var(--success);
    background: color-mix(in srgb, var(--success) 12%, transparent);
  }

  .tl-tag[data-type="status"] {
    color: var(--success);
    background: color-mix(in srgb, var(--success) 12%, transparent);
  }

  .tl-tag[data-type="error"] {
    color: var(--danger);
    background: color-mix(in srgb, var(--danger) 12%, transparent);
  }

  .tl-seq {
    flex: none;
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    color: var(--fg);
  }

  .tl-meta {
    flex: none;
    white-space: nowrap;
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  .tl-warn {
    flex: none;
    white-space: nowrap;
    color: var(--warning);
  }

  .tl-time {
    flex: none;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }

  /* 终态收尾行：成功只是一行灰字，失败才给整块底色，视觉上和"消息"区分开。 */
  .tl-final {
    padding: 8px 10px;
    border: 1px solid color-mix(in srgb, var(--border) 70%, transparent);
    border-radius: 8px;
    background: color-mix(in srgb, var(--fg) 2%, var(--panel));
  }

  .tl-final[data-ok="false"] {
    border-color: color-mix(in srgb, var(--danger) 35%, var(--border));
    border-left: 3px solid var(--danger);
    padding-left: 8px;
    background: color-mix(in srgb, var(--danger) 6%, var(--panel));
  }

  .tl-final-head {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 11px;
    color: var(--muted);
  }

  .tl-final-code {
    flex: none;
    white-space: nowrap;
    font-family: var(--font-mono);
    font-weight: 700;
    color: var(--success);
  }

  .tl-final[data-ok="false"] .tl-final-code {
    color: var(--danger);
  }

  /* 错误原因经常是一整句：独占一行、可换行、超高时内部滚动。 */
  .tl-final-msg {
    margin: 6px 0 0;
    max-height: 180px;
    overflow: auto;
    color: var(--fg);
    font-family: var(--font-mono);
    font-size: 11.2px;
    line-height: 1.5;
    white-space: pre-wrap;
    word-break: break-word;
  }

  .tl-code {
    margin: 0;
    padding: 10px 12px;
    overflow: auto;
    max-height: 320px;
    font-family: var(--font-mono);
    font-size: 11.8px;
    line-height: 1.55;
    white-space: pre-wrap;
    word-break: break-word;
  }

  .tl-code.is-plain {
    color: var(--fg);
  }

  .tl-empty-data {
    margin: 0;
    padding: 10px 12px;
    color: var(--muted);
    font-size: 11.2px;
  }

  .tl-note {
    padding: 2px 0;
    color: var(--muted);
    font-size: 10.5px;
    letter-spacing: 0.04em;
    text-align: center;
    text-transform: uppercase;
  }

  .grow {
    flex: 1;
  }

  @media (max-width: 620px) {
    .timeline {
      padding: 10px 10px 14px;
    }

    .timeline-head {
      margin: -10px -10px 0;
      padding: 8px 10px;
    }

    /* 窄屏优先保住状态与计数：分隔符可以省略。 */
    .timeline-sep {
      display: none;
    }

    /* 清空按钮收成纯图标：状态栏一行放不下「已连接 · 收到 12 条 · 清空消息」。 */
    .timeline-clear span {
      display: none;
    }

    .timeline-clear {
      width: 22px;
      padding: 0;
      justify-content: center;
    }
  }
</style>
