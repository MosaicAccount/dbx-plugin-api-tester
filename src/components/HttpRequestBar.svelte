<script>
  /**
   * HTTP 请求行（方法 / URL / 发送）。
   *
   * 单独拆出来是为了让它占满整行：下面的请求体、响应体才做左右分栏，
   * 方法、URL 这类"接口信息"不应该被响应栏挤窄。
   *
   * 下载入口不在这里：只有拿到文件响应之后才知道该不该给下载，见 ResponsePanel。
   */
  import Icon from "./Icon.svelte";
  import SelectMenu from "./SelectMenu.svelte";
  import TemplateInput from "./TemplateInput.svelte";
  import { HTTP_METHODS, isComposingEnter, methodTone } from "../lib/model.js";
  import { cancelCurrentRequest, cancelDownload, patchHttp, sendHttp, state as appState } from "../lib/store.js";

  /**
   * oncustommethod 由 App 提供：需要用户输入的自定义方法走模态框，
   * 组件只负责发出"想输入一个方法"的信号（组件不弹窗）。
   */
  let {
    t,
    http,
    sending = false,
    streamActive = false,
    canceling = false,
    download = null,
    oncustommethod = null,
  } = $props();

  /** 下载中也算 running（sending 同样为 true），但它有自己的取消通道。 */
  const downloading = $derived(Boolean(download));


  const methodItems = $derived(
    [...new Set([...HTTP_METHODS, http.method])].map((method) => ({
      value: method,
      label: method,
      labelTone: methodTone(method),
    })),
  );
</script>

<div class="request-bar">
  <SelectMenu
    class="method-menu"
    items={methodItems}
    value={http.method}
    ariaLabel="HTTP method"
    actionLabel={t("customMethod")}
    onaction={() => oncustommethod?.()}
    onchange={(value) => patchHttp({ method: value })}
  />
  <TemplateInput
    wrapperClass="url-input"
    value={http.url}
    placeholder={t("urlPlaceholder")}
    ariaLabel="URL"
    variables={$appState.variables}
    oninput={(value) => patchHttp({ url: value })}
    onkeydown={(event) => {
      // 输入法确认上屏的 Enter 只该结束候选词，不能顺手把请求发出去。
      if (event.key !== "Enter" || isComposingEnter(event)) return;
      event.preventDefault();
      if (!sending) void sendHttp();
    }}
  />
  <!-- 下载时 sending 同样为 true，必须先判 download，否则点的是"取消请求"而不是"取消下载"。 -->
  {#if downloading}
    <button
      class="btn btn-danger"
      type="button"
      title={t("stopDownload")}
      disabled={download.canceling}
      onclick={() => void cancelDownload()}
    >
      <Icon name="cancel" />
      {download.canceling ? t("stopping") : t("stopDownload")}
    </button>
  {:else if streamActive}
    <!-- 响应是事件流时请求其实已经"结束"，但连接还开着：这里必须能取消。 -->
    <button class="btn btn-danger" type="button" title={t("stop")} onclick={() => void cancelCurrentRequest()}>
      <Icon name="cancel" />
      {t("stop")}
    </button>
  {:else if sending}
    <!-- 请求可能长时间没有响应：发送中的按钮位置换成取消，避免误点重复发送。 -->
    <button
      class="btn btn-danger"
      type="button"
      title={t("stop")}
      disabled={canceling}
      onclick={() => void cancelCurrentRequest()}
    >
      <Icon name="cancel" />
      {canceling ? t("stopping") : t("stop")}
    </button>
  {:else}
    <button class="btn btn-primary" type="button" onclick={() => void sendHttp()}>
      <Icon name="send" />
      {t("send")}
    </button>
  {/if}
</div>
