<script>
  /**
   * 键值行编辑器（参数 / 请求头 / gRPC metadata 共用）。
   *
   * 只发事件、不改数据，所有变更都交给 store 的 patchKV / removeKV，
   * 这样这一份组件同时服务三处表单，行为不会各自漂移。
   */
  import { tick } from "svelte";
  import TemplateInput from "./TemplateInput.svelte";
  import { shouldAppendRowOnEnter } from "../lib/model.js";
  import { addKV, patchKV, removeKV, state as appState } from "../lib/store.js";

  let { t, scope, listName, rows = [], namePlaceholder = "", valuePlaceholder = "" } = $props();

  /** 追加行之后把焦点交给新行的「键」输入框，否则下一个字符会落在上一行。 */
  async function focusLastRowKey(container) {
    await tick();
    const inputs = container?.querySelectorAll(".kv-row:last-child input");
    if (inputs && inputs[1]) inputs[1].focus();
  }

  function onKey(event, index) {
    if (!shouldAppendRowOnEnter(event, index, rows.length)) return;
    event.preventDefault();
    // 容器要在同步阶段取好：事件派发结束后 currentTarget 会失效，target 才一直有效。
    const container = event.target.closest(".kv-editor");
    addKV(scope, listName);
    void focusLastRowKey(container);
  }
</script>

<div class="kv-editor">
  {#each rows as row, index (index)}
    <div class="kv-row">
      <input
        type="checkbox"
        checked={row.enabled !== false}
        title={t("enabled")}
        aria-label={t("enabled")}
        onchange={(event) => patchKV(scope, listName, index, { enabled: event.currentTarget.checked })}
      />
      <TemplateInput
        value={row.name}
        placeholder={namePlaceholder || t("key")}
        ariaLabel={namePlaceholder || t("key")}
        variables={$appState.variables}
        oninput={(value) => patchKV(scope, listName, index, { name: value })}
        onkeydown={(event) => onKey(event, index)}
      />
      <TemplateInput
        value={row.value}
        placeholder={valuePlaceholder || t("value")}
        ariaLabel={valuePlaceholder || t("value")}
        variables={$appState.variables}
        oninput={(value) => patchKV(scope, listName, index, { value })}
        onkeydown={(event) => onKey(event, index)}
      />
      <button
        class="kv-remove"
        type="button"
        title={t("remove")}
        aria-label={t("remove")}
        onclick={() => removeKV(scope, listName, index)}
      >
        <svg viewBox="0 0 11 11" width="11" height="11" fill="none" aria-hidden="true"
          ><path d="M2.5 2.5l6 6M8.5 2.5l-6 6" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" /></svg
        >
      </button>
    </div>
  {/each}
</div>
