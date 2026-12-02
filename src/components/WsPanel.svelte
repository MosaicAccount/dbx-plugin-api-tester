<script>
  /**
   * WebSocket 编辑面板（tab 内容）。
   *
   * 三个 tab：消息 / 握手头 / 选项。URL 与连接按钮在 WsRequestHead 里占满整行，
   * 这里只负责"连上之后发什么"和"握手时带什么"。
   */
  import Icon from "./Icon.svelte";
  import SelectMenu from "./SelectMenu.svelte";
  import KVEditor from "./KVEditor.svelte";
  import CodeEditor from "./CodeEditor.svelte";
  import {
    WS_MESSAGE_LIMIT,
    WS_TIMEOUT_DEFAULT,
    TIMEOUT_MAX,
    blankKV,
    byteLength,
    clampNumber,
    formatBytes,
    normalizeSubprotocols,
    subprotocolsText,
  } from "../lib/model.js";
  import { patchWs, sendWsMessage, showToast } from "../lib/store.js";

  /**
   * @type {{
   *   t: (key: string, variables?: Record<string, unknown>) => string,
   *   ws: any,
   *   stream?: any,
   *   defaultTimeout?: number,
   * }}
   */
  let { t, ws, stream = null, defaultTimeout = WS_TIMEOUT_DEFAULT } = $props();

  let tab = $state("message");
  /** 编辑期偏好：只影响高亮与格式化，不属于请求内容，所以不落快照。 */
  let editorMode = $state("text");

  // 变量名不能叫 state：Svelte 5 的 $state 是 rune，同名会互相遮蔽。
  const connectionState = $derived(stream?.state || "idle");
  const open = $derived(connectionState === "open");
  const busy = $derived(Boolean(stream?.busy));
  const bytes = $derived(byteLength(ws.messageText));
  const tooLarge = $derived(bytes > WS_MESSAGE_LIMIT);
  const canSend = $derived(open && !busy && String(ws.messageText || "").trim().length > 0 && !tooLarge);

  const modeItems = $derived([
    { value: "text", label: t("wsModeText") },
    { value: "json", label: "JSON" },
  ]);

  /**
   * 子协议输入框的草稿。
   *
   * 直接绑定到 ws.subprotocols 会在输入逗号时被 normalize 吃掉，用户永远打不出
   * 第二项；所以输入期保留原文，失焦（change）时才收敛成数组。
   */
  // 初值由下面的 $effect 从外部状态同步；这里不直接读 props，避免捕获旧值。
  let subprotocolDraft = $state("");
  /** 上一次从外部同步过来的规范文本；普通变量，不参与响应式。 */
  let lastExternal = "";

  $effect(() => {
    const external = subprotocolsText(ws.subprotocols);
    // 只在"外部值真的变了"时覆盖草稿。不能拿草稿反向比较：那样每次按键都会
    // 判定为不一致，用户刚输入的第一个字符立刻被清掉，输入框等于锁死。
    if (external === lastExternal) return;
    lastExternal = external;
    subprotocolDraft = external;
  });

  function commitSubprotocols() {
    const list = normalizeSubprotocols(subprotocolDraft);
    patchWs({ subprotocols: list });
    // 收敛后回写草稿：用户输入了非法分隔符时，这里会把规范形式显示出来。
    subprotocolDraft = subprotocolsText(list);
  }

  function formatMessage() {
    const raw = ws.messageText;
    if (!raw.trim()) return;
    try {
      patchWs({ messageText: JSON.stringify(JSON.parse(raw), null, 2) });
    } catch {
      showToast(t("invalidJson"), "error");
    }
  }
</script>

<div class="editor-pane">
  <div class="tabs">
    {#each ["message", "headers", "options"] as name (name)}
      <button class="tab" class:is-active={tab === name} type="button" onclick={() => (tab = name)}>
        {name === "message" ? t("wsMessageTab") : t(name)}
      </button>
    {/each}
  </div>

  {#if tab === "message"}
    <div class="tab-panel is-active tab-panel--fill">
      <!-- 发送按钮在输入框上方：长消息滚动时它不会被推到看不见的地方，
           也和 HTTP / gRPC 的「操作在编辑区之上」保持一致的阅读顺序。 -->
      <div class="panel-row">
        <SelectMenu items={modeItems} value={editorMode} ariaLabel={t("wsModeText")} onchange={(value) => (editorMode = value)} />
        <span class="ws-size" class:is-warn={tooLarge} title={t("wsMessageSizeHint", { limit: formatBytes(WS_MESSAGE_LIMIT) })}>
          {formatBytes(bytes)}
        </span>
        <span class="grow"></span>
        {#if editorMode === "json"}
          <button class="btn btn-ghost btn-sm" type="button" onclick={formatMessage}>
            <Icon name="format" />
            {t("format")}
          </button>
        {/if}
        <button class="btn btn-primary btn-sm" type="button" disabled={!canSend} title={t("wsSendHint")} onclick={() => void sendWsMessage()}>
          <Icon name="send" />
          {t("wsSend")}
        </button>
      </div>
      <CodeEditor
        value={ws.messageText}
        placeholder={editorMode === "json" ? t("wsMessagePlaceholderJson") : t("wsMessagePlaceholder")}
        ariaLabel={t("wsMessageTab")}
        json={editorMode === "json"}
        fill
        onchange={(value) => patchWs({ messageText: value })}
      />
      <p class="hint">{t("wsSendHint")}</p>
    </div>
  {:else if tab === "headers"}
    <div class="tab-panel is-active">
      <p class="hint">{t("wsHeadersHint")}</p>
      <KVEditor t={t} scope="ws" listName="headers" rows={ws.headers} namePlaceholder={t("key")} valuePlaceholder={t("value")} />
      <div class="panel-row">
        <button class="btn btn-ghost btn-sm" type="button" onclick={() => patchWs({ headers: [...ws.headers, blankKV()] })}>
          <Icon name="plus" />
          {t("addHeader")}
        </button>
      </div>
    </div>
  {:else}
    <div class="tab-panel is-active">
      <div class="form-grid">
        <div class="field">
          <span>{t("wsSubprotocols")}</span>
          <input
            class="input"
            type="text"
            spellcheck="false"
            autocomplete="off"
            aria-label={t("wsSubprotocols")}
            value={subprotocolDraft}
            oninput={(event) => (subprotocolDraft = event.currentTarget.value)}
            onchange={commitSubprotocols}
            onblur={commitSubprotocols}
          />
          <p class="hint">{t("wsSubprotocolsHint")}</p>
        </div>
        <div class="field">
          <span>{t("timeout")}</span>
          <input
            class="input"
            type="number"
            min="1"
            max={TIMEOUT_MAX}
            step="1000"
            aria-label={t("timeout")}
            value={ws.timeoutMs}
            oninput={(event) =>
              patchWs({ timeoutMs: clampNumber(event.currentTarget.value, WS_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX) })}
          />
          <button class="link-btn field-action" type="button" onclick={() => patchWs({ timeoutMs: defaultTimeout })}>
            {t("useDefaultTimeout", { value: defaultTimeout })}
          </button>
          <!-- 握手超时只管到 101 为止；之后的时长由会话的空闲/最长上限负责。 -->
          <p class="hint">{t("wsTimeoutHint")}</p>
        </div>
        <label class="check">
          <input
            type="checkbox"
            checked={Boolean(ws.skipTlsVerify)}
            onchange={(event) => patchWs({ skipTlsVerify: event.currentTarget.checked })}
          />
          <span>{t("skipTls")}</span>
        </label>
      </div>
      <p class="hint warn">{t("tlsHint")}</p>
      <p class="hint">{t("wsSessionLimits")}</p>
    </div>
  {/if}
</div>

<style>
  .grow {
    flex: 1;
  }

  .ws-size {
    flex: none;
    color: var(--muted);
    font-family: var(--font-mono);
    font-size: 11px;
    font-variant-numeric: tabular-nums;
  }

  /* 超限时只改颜色不改布局：发送按钮此刻是禁用的，原因就在旁边。 */
  .ws-size.is-warn {
    color: var(--danger);
    font-weight: 600;
  }

  .field-action {
    padding: 0;
    color: var(--muted);
    font-size: 11px;
    text-align: left;
    white-space: nowrap;
  }

  .field-action:hover {
    color: var(--fg);
    text-decoration: underline;
  }
</style>
