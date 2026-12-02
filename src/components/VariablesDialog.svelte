<script>
  /**
   * 变量与环境编辑弹窗。
   *
   * 布局分三区，避免一大团看不清结构：
   * - 左栏「环境」：选要编辑的环境，并直接勾选把某个环境应用到请求上；
   * - 右栏「变量」：当前环境的名字与变量表格，新增变量放在表头右侧；
   * - 底部动作栏：左边是导入 / 导出，右边是关闭与应用。
   *
   * 所有修改都直接落到 store（唯一状态来源），这里只维护"正在编辑哪个作用域"这类
   * 纯展示状态。环境与变量都是即时保存的。
   */
  import { untrack } from "svelte";
  import Icon from "./Icon.svelte";
  import Modal from "./Modal.svelte";
  import * as host from "../lib/host.js";
  import {
    VARIABLE_COUNT_LIMIT,
    duplicateVariableNames,
    variableNameIssue,
  } from "../lib/model.js";
  import {
    addEnvironment,
    addVariable,
    deleteEnvironment,
    duplicateEnvironment,
    exportVariablesEnvironment,
    importEnvText,
    importVariablesEnvironment,
    patchVariable,
    removeVariable,
    renameEnvironment,
    setActiveEnvironment,
    showToast,
  } from "../lib/store.js";

  let { t, variables, activeEnvironmentId = "", onclose } = $props();

  let dialog = $state(null);
  let fileInput = $state(null);
  /** 当前编辑作用域："global" 或环境 id。 */
  let scope = $state(untrack(() => activeEnvironmentId || "global"));
  /** 环境重命名的编辑值；失焦时提交。 */
  let envName = $state("");
  /** 每行 secret 是否临时显示明文；key 为 `${scope}:${index}`。 */
  let revealed = $state({});
  let includeSecrets = $state(false);
  /**
   * 待确认删除的环境；null 表示没有确认框。
   *
   * 删除一整个环境（连同它的全部变量）不可撤销，所以走一次确认弹窗——
   * 之前是"同一个按钮点两次"，第二次的含义要用户自己猜，容易误删。
   */
  let deleteTarget = $state(null);
  /** 变量表本体；新增一行后用它把焦点放到新行的名称输入框。 */
  let tableEl = $state(null);
  /** 左侧作用域列表；用来把当前作用域滚进视野。 */
  let scopesEl = $state(null);

  const currentEnv = $derived(variables.environments.find((env) => env.id === scope) || null);
  const rows = $derived(scope === "global" ? variables.globals : currentEnv?.variables || []);
  const duplicates = $derived(duplicateVariableNames(rows));
  const namedCount = $derived(rows.filter((row) => String(row.name || "").trim()).length);
  /** 正在编辑的环境是否就是生效的那个；是的话「应用」没有意义。 */
  const alreadyApplied = $derived(Boolean(currentEnv) && currentEnv.id === activeEnvironmentId);

  // 切换作用域或别处改名后，把输入框同步成最新名字；用户正在输入时 store 不变，
  // 所以不会被中途覆盖。
  $effect(() => {
    envName = currentEnv?.name || "";
  });

  /**
   * 把当前作用域滚进左侧列表的可视区。
   *
   * 打开弹窗时作用域默认是顶栏正在生效的环境，环境一多它很可能在列表可视区之外，
   * 用户会以为"没选中任何环境"。这里只调列表自身的 scrollTop，不去动页面或弹窗的滚动。
   */
  $effect(() => {
    void scope;
    const list = scopesEl;
    const row = list?.querySelector(".vars-scope.is-active");
    if (!list || !row) return;
    const listRect = list.getBoundingClientRect();
    const rowRect = row.getBoundingClientRect();
    if (rowRect.top >= listRect.top && rowRect.bottom <= listRect.bottom) return;
    list.scrollTop += rowRect.top - listRect.top - 6;
  });

  $effect(() => {
    dialog?.showModal();
    return () => {
      if (dialog?.open) dialog.close();
    };
  });

  function close() {
    onclose?.();
  }

  function onKeydown(event) {
    if (event.key !== "Escape") return;
    event.preventDefault();
    close();
  }

  /** 提交环境改名；名字清空时保持原名，不让输入框把环境改成无名字。 */
  function commitEnvName() {
    if (!currentEnv) return;
    if (!renameEnvironment(currentEnv.id, envName)) envName = currentEnv.name;
  }

  function onSelectEnv(id) {
    scope = id;
  }

  /**
   * 底部「应用」：把左侧当前选中的那个环境应用到请求（顶栏那份生效环境）。
   *
   * 应用哪个只由"选中的环境"决定，行内不再单独放按钮：先点环境名切换选中，
   * 再点应用，路径唯一，不会出现"勾了一个、编辑另一个"的歧义。
   */
  function onApplyCurrent() {
    if (!currentEnv || currentEnv.id === activeEnvironmentId) return;
    setActiveEnvironment(currentEnv.id);
    showToast(t("environmentApplied", { name: currentEnv.name }), "ok");
  }

  function onCreateEnvironment() {
    const id = addEnvironment();
    if (id) scope = id;
  }

  function onDuplicateEnvironment(id) {
    const copy = duplicateEnvironment(id);
    if (copy) scope = copy;
  }

  function onDeleteEnvironment(env) {
    deleteTarget = { id: env.id, name: env.name, count: env.variables.length };
  }

  function onDeleteResolved(result) {
    const target = deleteTarget;
    deleteTarget = null;
    if (result !== true || !target) return;
    // 删掉的正好是正在编辑的作用域：先退回全局，避免右侧面板指向一个不存在的环境。
    if (scope === target.id) scope = "global";
    deleteEnvironment(target.id);
  }

  /**
   * 新增一行并聚焦它的名称输入框。
   *
   * 不聚焦的话，用户点完「＋」还得再点一次输入框才能开始输入；新增行在下一帧
   * 才渲染，所以用 queueMicrotask 等 DOM 更新完。
   */
  function onAddVariable() {
    if (!addVariable(scope)) return;
    queueMicrotask(() => {
      const rowsEls = tableEl?.querySelectorAll("tbody tr");
      const input = rowsEls?.[rowsEls.length - 1]?.querySelector("input.cell-input");
      input?.focus();
    });
  }

  function toggleReveal(index) {
    const key = `${scope}:${index}`;
    revealed = { ...revealed, [key]: !revealed[key] };
  }

  // ---------------------------------------------------------------- 导入 / 导出

  function readFileText(file) {
    if (typeof file.text === "function") return file.text();
    return new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result ?? ""));
      reader.onerror = () => reject(reader.error || new Error("read failed"));
      reader.readAsText(file);
    });
  }

  /** 先按宿主文件对话框读，宿主不支持时退回 `<input type="file">`。 */
  async function onImport() {
    if (host.canPickFiles()) {
      try {
        const picked = await host.pickTextFiles({ multiple: false });
        if (picked) {
          if (picked.length) applyImported(picked[0]);
          return;
        }
      } catch {
        // 宿主文件对话框不可用，继续走浏览器选择器。
      }
    }
    if (fileInput) fileInput.value = "";
    fileInput?.click();
  }

  async function onFileInput(event) {
    const input = event.currentTarget;
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    try {
      applyImported({ name: file.name, content: await readFileText(file) });
    } catch {
      applyImported({ name: file.name, content: "", error: "unreadable" });
    }
  }

  function applyImported(entry) {
    // 去掉 UTF-8 BOM：Windows 编辑器保存的 JSON 常带 BOM，JSON.parse 会直接失败，
    // 用户看到的是"不是环境文件"这种误导性提示。
    const content = String(entry?.content || "").replace(/^\uFEFF/, "");
    // 读不出来时两类文件都归为"导入失败"，用户能做的动作相同。
    if (entry?.error || !content.trim()) {
      showToast(t("environmentImportInvalid"), "error");
      return;
    }
    // 按内容分流：`.env` 是逐行 KEY=VALUE，不是 JSON；以前只认 JSON，
    // README 承诺的 .env 导入点了就会报"不是环境文件"。
    if (!content.trimStart().startsWith("{")) {
      const envId = importEnvText(content, entry.name);
      if (envId) scope = envId;
      return;
    }
    let value;
    try {
      value = JSON.parse(content);
    } catch {
      showToast(t("environmentImportInvalid"), "error");
      return;
    }
    const id = importVariablesEnvironment(value);
    if (id) scope = id;
  }

  function onExport(format) {
    void exportVariablesEnvironment(scope, format, { includeSecrets });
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
  <div
    class="modal modal--wide modal--vars"
    role="dialog"
    tabindex="-1"
    aria-modal="true"
    aria-labelledby="variables-title"
    onkeydown={onKeydown}
  >
    <header class="vars-header">
      <h2 id="variables-title">{t("variablesTitle")}</h2>
    </header>

    <div class="vars-layout">
      <!-- 左栏：环境列表。勾选框直接把环境应用到请求上，和"编辑哪个环境"分开。 -->
      <section class="vars-col vars-col--scopes" aria-labelledby="vars-scopes-title">
        <div class="vars-col-head">
          <span class="vars-col-title" id="vars-scopes-title">{t("variablesEnvironments")}</span>
          <button class="link-btn" type="button" onclick={onCreateEnvironment}>{t("addEnvironment")}</button>
        </div>
        <aside class="vars-scopes" bind:this={scopesEl}>
          <button
            class="vars-scope"
            class:is-active={scope === "global"}
            type="button"
            onclick={() => onSelectEnv("global")}
          >
            <span class="vars-scope-name">{t("variablesGlobals")}</span>
            <span class="vars-scope-hint">{variables.globals.length}</span>
          </button>
          {#each variables.environments as env (env.id)}
            <div class="vars-scope-row">
              <button
                class="vars-scope"
                class:is-active={scope === env.id}
                class:is-in-use={env.id === activeEnvironmentId}
                type="button"
                onclick={() => onSelectEnv(env.id)}
              >
                <span class="vars-scope-name">{env.name}</span>
                {#if env.id === activeEnvironmentId}
                  <span class="vars-scope-state">{t("environmentInUse")}</span>
                {/if}
              </button>
              <span class="vars-scope-actions">
                <button
                  class="icon-btn"
                  type="button"
                  title={t("duplicate")}
                  aria-label={t("duplicate")}
                  onclick={() => onDuplicateEnvironment(env.id)}
                >
                  <svg viewBox="0 0 13 13" width="12" height="12" fill="none" aria-hidden="true"
                    ><rect x="4.2" y="4.2" width="6.3" height="6.3" rx="1.2" stroke="currentColor" stroke-width="1.2"
                    /><path d="M8.6 2.5H3.5a1 1 0 0 0-1 1v5.1" stroke="currentColor" stroke-width="1.2" stroke-linecap="round"
                  /></svg
                >
                </button>
                <button
                  class="icon-btn"
                  type="button"
                  title={t("deleteEnvironment")}
                  aria-label={t("deleteEnvironment")}
                  onclick={() => onDeleteEnvironment(env)}
                >
                  <svg viewBox="0 0 13 13" width="12" height="12" fill="none" aria-hidden="true"
                    ><path d="M3.2 3.2l6.6 6.6M9.8 3.2l-6.6 6.6" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" /></svg
                  >
                </button>
              </span>
            </div>
          {/each}
        </aside>
      </section>

      <!-- 右栏：当前环境的变量表格。 -->
      <section class="vars-col" aria-labelledby="vars-table-title">
        <div class="vars-col-head">
          {#if currentEnv}
            <input
              class="input vars-env-name"
              value={envName}
              aria-label={t("environment")}
              placeholder={t("environment")}
              spellcheck="false"
              oninput={(event) => (envName = event.currentTarget.value)}
              onchange={commitEnvName}
              onblur={commitEnvName}
            />
          {:else}
            <strong class="vars-env-name vars-env-name--static" id="vars-table-title">{t("variablesGlobals")}</strong>
          {/if}
          <span class="hint">{t("variableCount", { count: namedCount })}</span>
          <button
            class="btn btn-ghost btn-sm vars-add"
            type="button"
            disabled={namedCount >= VARIABLE_COUNT_LIMIT}
            onclick={onAddVariable}
          >
            <svg viewBox="0 0 13 13" width="12" height="12" fill="none" aria-hidden="true"
              ><path d="M6.5 2.9v7.2M2.9 6.5h7.2" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" /></svg
            >
            {t("addVariable")}
          </button>
        </div>

        <div class="vars-table">
          <!-- 真表格（colgroup + table-layout: fixed）：列宽由一套定义决定，
               表头与每一行天然对齐。新增变量放在表头最右侧，不再单独占一行。 -->
          <table class="vars-grid" bind:this={tableEl}>
            <colgroup>
              <col class="col-enabled" />
              <col class="col-name" />
              <col class="col-value" />
              <col class="col-secret" />
              <col class="col-remove" />
            </colgroup>
            <thead>
              <tr>
                <th scope="col"><span class="visually-hidden">{t("enabled")}</span></th>
                <th scope="col">{t("variableName")}</th>
                <th scope="col">{t("variableValue")}</th>
                <th scope="col" class="col-center">{t("variableSecret")}</th>
                <th scope="col" class="cell-remove"><span class="visually-hidden">{t("remove")}</span></th>
              </tr>
            </thead>
            <tbody>
              {#each rows as row, index (index)}
                {@const nameIssue = variableNameIssue(row.name)}
                {@const duplicate = duplicates.includes(String(row.name || "").trim())}
                {@const revealKey = `${scope}:${index}`}
                <tr class:is-disabled={row.enabled === false}>
                  <td class="cell-check">
                    <input
                      type="checkbox"
                      checked={row.enabled !== false}
                      title={t("enabled")}
                      aria-label={t("enabled")}
                      onchange={(event) => patchVariable(scope, index, { enabled: event.currentTarget.checked })}
                    />
                  </td>
                  <td>
                    <input
                      class="cell-input"
                      class:is-invalid={nameIssue === "invalid" || duplicate}
                      value={row.name}
                      placeholder={t("variableName")}
                      spellcheck="false"
                      autocomplete="off"
                      aria-label={t("variableName")}
                      aria-invalid={nameIssue === "invalid" || duplicate}
                      oninput={(event) => patchVariable(scope, index, { name: event.currentTarget.value })}
                    />
                    {#if nameIssue === "invalid"}
                      <span class="vars-error">{t("variableNameInvalid")}</span>
                    {:else if duplicate}
                      <span class="vars-warn">{t("variableDuplicate")}</span>
                    {/if}
                  </td>
                  <td class="cell-value">
                    <input
                      class="cell-input"
                      class:has-reveal={row.secret === true}
                      type={row.secret && !revealed[revealKey] ? "password" : "text"}
                      value={row.value}
                      placeholder={t("variableValue")}
                      spellcheck="false"
                      autocomplete="off"
                      aria-label={t("variableValue")}
                      oninput={(event) => patchVariable(scope, index, { value: event.currentTarget.value })}
                    />
                    {#if row.secret}
                      <button
                        class="icon-btn cell-reveal"
                        type="button"
                        title={revealed[revealKey] ? t("hideSecret") : t("showSecret")}
                        aria-label={revealed[revealKey] ? t("hideSecret") : t("showSecret")}
                        onclick={() => toggleReveal(index)}
                      >
                        {#if revealed[revealKey]}
                          <svg viewBox="0 0 14 14" width="13" height="13" fill="none" aria-hidden="true"
                            ><path d="M1.5 7s2-3.5 5.5-3.5S12.5 7 12.5 7 10.5 10.5 7 10.5 1.5 7 1.5 7Z" stroke="currentColor" stroke-width="1.2"
                            /><circle cx="7" cy="7" r="1.6" stroke="currentColor" stroke-width="1.2" /></svg
                          >
                        {:else}
                          <svg viewBox="0 0 14 14" width="13" height="13" fill="none" aria-hidden="true"
                            ><path d="M2 2l10 10M5.6 3.9A6.6 6.6 0 0 1 7 3.5C10.5 3.5 12.5 7 12.5 7a10 10 0 0 1-2.1 2.5M8.6 10.4A6.4 6.4 0 0 1 7 10.5C3.5 10.5 1.5 7 1.5 7a10 10 0 0 1 2.4-2.7" stroke="currentColor" stroke-width="1.2" stroke-linecap="round"
                            /></svg
                          >
                        {/if}
                      </button>
                    {/if}
                  </td>
                  <td class="cell-center">
                    <input
                      type="checkbox"
                      checked={row.secret === true}
                      title={t("variableSecret")}
                      aria-label={t("variableSecret")}
                      onchange={(event) => patchVariable(scope, index, { secret: event.currentTarget.checked })}
                    />
                  </td>
                  <td class="cell-remove">
                    <button
                      class="icon-btn"
                      type="button"
                      title={t("remove")}
                      aria-label={t("remove")}
                      onclick={() => removeVariable(scope, index)}
                    >
                      <svg viewBox="0 0 11 11" width="11" height="11" fill="none" aria-hidden="true"
                        ><path d="M2.5 2.5l6 6M8.5 2.5l-6 6" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" /></svg
                      >
                    </button>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
          {#if !rows.length}
            <p class="vars-empty hint">{t("variablesEmpty")}</p>
          {/if}
        </div>
      </section>
    </div>

    <footer class="modal-actions vars-actions">
      <div class="vars-actions-group vars-io">
        <!-- 导入与导出分组，按钮文案也带动词：只排格式名时，用户会以为它们都是导入入口。 -->
        <div class="vars-io-section" role="group" aria-label={t("importLabel")}>
          <button class="btn btn-ghost btn-sm" type="button" onclick={onImport}>
            <Icon name="import" />
            {t("importEnvironmentFile")}
          </button>
        </div>
        <span class="vars-io-divider" aria-hidden="true"></span>
        <div class="vars-io-section" role="group" aria-label={t("exportLabel")}>
          <label class="vars-include">
            <input type="checkbox" bind:checked={includeSecrets} />
            <span>{t("includeSecrets")}</span>
          </label>
          <button class="btn btn-ghost btn-sm" type="button" onclick={() => onExport("postman")}>
            <Icon name="export" />
            {t("exportPostmanEnvironment")}
          </button>
          <button class="btn btn-ghost btn-sm" type="button" onclick={() => onExport("dotenv")}>
            <Icon name="export" />
            {t("exportDotEnv")}
          </button>
        </div>
      </div>
      <div class="vars-actions-group">
        <button class="btn btn-ghost" type="button" onclick={close}>
          <Icon name="cancel" />
          {t("close")}
        </button>
        <button
          class="btn btn-primary"
          type="button"
          disabled={!currentEnv || alreadyApplied}
          title={currentEnv ? t("applyEnvironment", { name: currentEnv.name }) : t("globalsAlwaysApplied")}
          onclick={onApplyCurrent}
        >
          <Icon name="check" />
          {alreadyApplied ? t("applied") : t("apply")}
        </button>
      </div>
    </footer>

    <input
      class="hidden-input"
      type="file"
      accept=".json,.env,application/json,text/plain"
      bind:this={fileInput}
      onchange={onFileInput}
      aria-hidden="true"
      tabindex="-1"
    />
  </div>
</dialog>

<!-- 删除环境确认：单独一个模态框，叠加在变量弹窗之上（top layer 保证层级）。 -->
{#if deleteTarget}
  <Modal
    {t}
    title={t("deleteEnvironmentTitle")}
    message={t("deleteEnvironmentMessage", { name: deleteTarget.name, count: deleteTarget.count })}
    confirmLabel={t("delete")}
    danger={true}
    onresolve={onDeleteResolved}
  />
{/if}
