<script>
  /**
   * 集合导入预览弹窗。
   *
   * 打开时数据已经解析完（sidecar 的 collection/parse），这里只做确认：
   * 目标目录、同名冲突策略，以及在写入前把警告和跳过项逐条说清楚。
   */
  import { untrack } from "svelte";
  import Icon from "./Icon.svelte";
  import SelectMenu from "./SelectMenu.svelte";
  import { COLLECTION_FORMAT_KEYS, collectionNoticeKey } from "../lib/model.js";

  let { t, preview, folders = [], busy = false, onconfirm, oncancel } = $props();

  let dialog = $state(null);
  let targetFolder = $state("");
  let conflict = $state("copy");
  /** 每类提示最多直接展示几条，其余折成 "+N"。 */
  const NOTICE_PREVIEW = 6;

  const plan = $derived(preview?.plan || {});
  const requests = $derived(Array.isArray(plan.requests) ? plan.requests : []);
  const warnings = $derived(Array.isArray(plan.warnings) ? plan.warnings : []);
  const skipped = $derived(Array.isArray(plan.skipped) ? plan.skipped : []);
  const variables = $derived(Array.isArray(plan.variables) ? plan.variables : []);
  const formatLabel = $derived(
    COLLECTION_FORMAT_KEYS[plan.format] ? t(COLLECTION_FORMAT_KEYS[plan.format]) : String(plan.format || ""),
  );
  const folderItems = $derived([
    { value: "", label: t("ungrouped") },
    ...folders.map((folder) => ({ value: folder, label: folder })),
  ]);

  /** 统计目标目录下会新建的目录数（后端已给出目录列表，这里直接展示）。 */
  const folderCount = $derived(Array.isArray(plan.folders) ? plan.folders.length : 0);

  const visibleWarnings = $derived(warnings.slice(0, NOTICE_PREVIEW));
  const visibleSkipped = $derived(skipped.slice(0, NOTICE_PREVIEW));

  $effect(() => {
    dialog?.showModal();
    return () => {
      if (dialog?.open) dialog.close();
    };
  });

  function close() {
    oncancel?.();
  }

  function confirm() {
    onconfirm?.({ folder: untrack(() => targetFolder), conflict: untrack(() => conflict) });
  }
</script>

<dialog
  class="modal-backdrop"
  bind:this={dialog}
  oncancel={(event) => {
    event.preventDefault();
    close();
  }}
  onclick={(event) => {
    if (event.target === dialog) close();
  }}
>
  <div class="modal modal--wide modal--import" role="dialog" tabindex="-1" aria-modal="true" aria-labelledby="import-title">
    <h2 id="import-title">{t("importCollectionTitle")}</h2>

    <div class="import-meta">
      <div class="import-meta-row">
        <span class="modal-label">{t("importFileName")}</span>
        <span class="import-file" title={preview?.fileName}>{preview?.fileName}</span>
      </div>
      <div class="import-meta-row">
        <span class="modal-label">{t("importFormat")}</span>
        <span class="import-format">{formatLabel}</span>
      </div>
      {#if plan.title}
        <div class="import-meta-row">
          <span class="import-title">{plan.title}</span>
        </div>
      {/if}
    </div>

    <div class="import-chips">
      <span class="import-chip import-chip--primary">{t("importRequestCount", { count: requests.length })}</span>
      {#if folderCount}
        <span class="import-chip">{t("importFolderCount", { count: folderCount })}</span>
      {/if}
      {#if variables.length}
        <span class="import-chip">{t("importVariableCount", { count: variables.length })}</span>
      {/if}
      {#if warnings.length}
        <span class="import-chip import-chip--warn">{t("importWarningCount", { count: warnings.length })}</span>
      {/if}
      {#if skipped.length}
        <span class="import-chip import-chip--warn">{t("importSkippedCount", { count: skipped.length })}</span>
      {/if}
    </div>

    <div class="import-fields">
      <div class="modal-field">
        <span class="modal-label">{t("importTargetFolder")}</span>
        <SelectMenu items={folderItems} value={targetFolder} onchange={(value) => (targetFolder = value)} />
      </div>
      <div class="modal-field">
        <span class="modal-label">{t("importConflict")}</span>
        <div class="import-choices">
          <label class="import-choice">
            <input type="radio" value="copy" bind:group={conflict} />
            <span>{t("conflictCopy")}</span>
          </label>
          <label class="import-choice">
            <input type="radio" value="skip" bind:group={conflict} />
            <span>{t("conflictSkip")}</span>
          </label>
        </div>
      </div>
    </div>

    {#if visibleWarnings.length}
      <section class="import-notices" aria-label={t("collectionWarningsTitle")}>
        <h3>{t("collectionWarningsTitle")}</h3>
        <ul>
          {#each visibleWarnings as notice, index (index)}
            <li>
              <span class="import-notice-text">{t(collectionNoticeKey(notice.code), { detail: notice.detail || "", path: notice.path || "" })}</span>
              {#if notice.path}
                <span class="import-notice-path" title={notice.path}>{notice.path}</span>
              {/if}
            </li>
          {/each}
        </ul>
        {#if warnings.length > visibleWarnings.length}
          <p class="hint">{t("collectionNoticeMore", { count: warnings.length - visibleWarnings.length })}</p>
        {/if}
      </section>
    {/if}

    {#if visibleSkipped.length}
      <section class="import-notices" aria-label={t("collectionSkippedTitle")}>
        <h3>{t("collectionSkippedTitle")}</h3>
        <ul>
          {#each visibleSkipped as notice, index (index)}
            <li>
              <span class="import-notice-text">{t(collectionNoticeKey(notice.code), { detail: notice.detail || "", path: notice.path || "" })}</span>
              {#if notice.path}
                <span class="import-notice-path" title={notice.path}>{notice.path}</span>
              {/if}
            </li>
          {/each}
        </ul>
        {#if skipped.length > visibleSkipped.length}
          <p class="hint">{t("collectionNoticeMore", { count: skipped.length - visibleSkipped.length })}</p>
        {/if}
      </section>
    {/if}

    <div class="modal-actions">
      <span class="grow"></span>
      <button class="btn btn-ghost" type="button" onclick={close}>
        <Icon name="cancel" />
        {t("importCancel")}
      </button>
      <button class="btn btn-primary" type="button" disabled={busy} onclick={confirm}>
        <Icon name="import" />
        {t("importConfirm", { count: requests.length })}
      </button>
    </div>
  </div>
</dialog>
