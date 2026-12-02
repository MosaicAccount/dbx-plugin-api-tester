<script>
  /**
   * WebSocket 请求行：URL 与连接/断开按钮。
   *
   * 与 HTTP 的 HttpRequestBar 平级而不是复用：WS 没有方法动词，主操作是
   * 「连接 / 断开」而不是「发送」，按钮语义和状态机都不一样。
   *
   * 连接状态只在时间线头部显示一处：`connectWs` 会先同步写入
   * `stream.kind = "ws"` 再调 RPC，所以点下连接的瞬间时间线就已经在，
   * 这里再放一个徽标会和它重复。空闲态没有会话，由「连接」按钮本身表达。
   */
  import Icon from "./Icon.svelte";
  import TemplateInput from "./TemplateInput.svelte";
  import { isComposingEnter, wsEnterAction } from "../lib/model.js";
  import { cancelCurrentRequest, closeWs, connectWs, patchWs, reconnectWs, state as appState } from "../lib/store.js";

  let { t, ws, stream = null } = $props();

  const state = $derived(stream?.state || "idle");
  const connecting = $derived(state === "connecting");
  const open = $derived(state === "open");
  const closing = $derived(state === "closing");
</script>

<div class="request-bar">
  <TemplateInput
    wrapperClass="url-input"
    value={ws.url}
    placeholder={t("wsUrlPlaceholder")}
    ariaLabel="WebSocket URL"
    variables={$appState.variables}
    oninput={(value) => patchWs({ url: value })}
    onkeydown={(event) => {
      // 输入法确认上屏的 Enter 只该结束候选词，不能顺手把连接建起来。
      if (event.key !== "Enter" || isComposingEnter(event)) return;
      event.preventDefault();
      // 已连接时回车是"连到新地址"：先关后连，断开留给按钮。
      const action = wsEnterAction(stream);
      if (action === "none") return;
      if (action === "reconnect") void reconnectWs();
      else void connectWs();
    }}
  />
  {#if connecting}
    <button class="btn btn-danger" type="button" title={t("stop")} onclick={() => void cancelCurrentRequest()}>
      <Icon name="cancel" />
      {t("stop")}
    </button>
  {:else if open || closing}
    <!-- 关连接要等对端 echo（后端最多等 3 秒），期间按钮保持禁用避免重复提交。 -->
    <button class="btn btn-danger" type="button" title={t("wsDisconnect")} disabled={closing} onclick={() => void closeWs()}>
      <Icon name="disconnect" />
      {closing ? t("wsClosing") : t("wsDisconnect")}
    </button>
  {:else}
    <button class="btn btn-primary" type="button" onclick={() => void connectWs()}>
      <Icon name="connect" />
      {t("wsConnect")}
    </button>
  {/if}
</div>
