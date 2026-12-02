<script>
  /**
   * 接口导出弹窗。
   *
   * 结构是"格式 → 选接口 → 环境"三段，和导出文件里真正会写进去的东西一一对应：
   * 格式决定文档长相，目录树决定导出哪些接口，环境决定带上哪一套变量。
   *
   * 范围不再有"整个侧栏 / 单个目录 / 当前请求"这类抽象选项：勾选树上的目录或接口
   * 即可任意组合，目录行是三次态，勾目录等于勾它下面所有接口（含子目录）。
   */
  import { untrack } from "svelte";
  import Icon from "./Icon.svelte";
  import SelectMenu from "./SelectMenu.svelte";
  import {
    collectionNoticeKey,
    entryMethod,
    folderAncestors,
    methodTone,
    normalizeFolder,
    stripMethodPrefix,
  } from "../lib/model.js";

  let {
    t,
    folders = [],
    savedIndex = [],
    environments = [],
    globals = [],
    activeEnvironmentId = "",
    busy = false,
    result = null,
    onexport,
    onclearresult,
    onclose,
  } = $props();

  /**
   * 树的扁平行：目录行负责分组，接口行是可选叶子。
   *
   * @typedef {{ kind: "folder", key: string, path: string, name: string, depth: number, ids: string[] }} FolderRow
   * @typedef {{ kind: "request", key: string, id: string, name: string, method: string, grpc: boolean, tone: string, disabled: boolean, depth: number }} RequestRow
   */
  let dialog = $state(null);
  let target = $state("openapi3");
  /** 勾选的接口 id；用对象而非 Set，改动时换引用即可触发更新。 */
  let picked = $state({});
  /** 展开的目录；默认全部收起，先看到目录结构和数量，再按需展开。 */
  let opened = $state({});
  /**
   * 随导出一起写进文档的变量作用域：环境 id、`"global"` 或空串（不导出）。
   *
   * 默认选生效环境；没有生效环境但有全局变量时选「全局变量」——只用全局变量的
   * 用户以前导出的文档里一个变量都没有。
   */
  let environmentId = $state(
    untrack(() => activeEnvironmentId || (globals.some((row) => String(row.name || "").trim()) ? "global" : "")),
  );
  /** 落盘语法：OpenAPI / Swagger 可选 JSON 或 YAML；Postman 只有 JSON。 */
  let syntax = $state("json");

  // 文件名按各自规范的约定：OpenAPI / Swagger 的根文档就叫 openapi.* / swagger.*，
  // Postman 官方导出名是 <集合名>.postman_collection.json。
  const extension = $derived(syntax === "yaml" ? ".yaml" : ".json");
  /** 顶层只有两族；OpenAPI 族在下面再选具体版本。 */
  const family = $derived(target === "postman" ? "postman" : "openapi");
  const formatFamilies = $derived([
    {
      value: "openapi",
      label: t("formatFamilyOpenAPI"),
      hint: target === "swagger2" ? `swagger${extension}` : `openapi${extension}`,
    },
    { value: "postman", label: t("formatFamilyPostman"), hint: ".postman_collection.json" },
  ]);
  const openapiTargets = $derived([
    { value: "openapi3", label: t("formatOpenAPI") },
    { value: "openapi31", label: t("formatOpenAPI31") },
    { value: "swagger2", label: t("formatSwagger") },
  ]);

  const environmentItems = $derived([
    { value: "", label: t("noEnvironment") },
    // 全局变量也是一个可选作用域：与环境互斥，选择哪个就导出哪个。
    { value: "global", label: t("globals") },
    ...environments.map((env) => ({ value: env.id, label: env.name })),
  ]);

  /** 能写进文档的请求：gRPC 没有对应的文件格式，展示出来但不参与勾选。 */
  const exportable = $derived(savedIndex.filter((entry) => entry.protocol !== "grpc"));

  /** 目录 → 该目录（含子目录）下的所有接口 id。 */
  const folderIds = $derived.by(() => {
    const map = {};
    for (const entry of exportable) {
      const folder = normalizeFolder(entry.folder);
      if (!folder) continue;
      for (const path of folderAncestors(folder)) {
        (map[path] ||= []).push(entry.id);
      }
    }
    return map;
  });

  /** 渲染用的扁平行列表：目录在前、接口随其后，靠 depth 缩进。 */
  /** @type {Array<FolderRow | RequestRow>} */
  const rows = $derived.by(() => {
    /** @type {Array<FolderRow | RequestRow>} */
    const list = [];
    const visible = new Set();
    for (const path of folders) {
      const parent = path.slice(0, Math.max(0, path.lastIndexOf("/")));
      if (parent && (!visible.has(parent) || !opened[parent])) continue;
      visible.add(path);
      const depth = path.split("/").filter(Boolean).length - 1;
      list.push(/** @type {FolderRow} */ ({
        kind: "folder",
        key: `f:${path}`,
        path,
        name: path.split("/").filter(Boolean).pop() || path,
        depth,
        ids: folderIds[path] || [],
      }));
      if (!opened[path]) continue;
      for (const entry of savedIndex) {
        if (normalizeFolder(entry.folder) !== path) continue;
        list.push(requestRow(entry, depth + 1));
      }
    }
    for (const entry of savedIndex) {
      if (normalizeFolder(entry.folder)) continue;
      list.push(requestRow(entry, 0));
    }
    return list;
  });

  /** @returns {RequestRow} */
  function requestRow(entry, depth) {
    const method = entry.protocol === "grpc" ? "gRPC" : entry.method || "GET";
    return {
      kind: "request",
      key: `r:${entry.id}`,
      id: entry.id,
      name: stripMethodPrefix(entry.name || t("untitled"), method),
      method,
      grpc: entry.protocol === "grpc",
      tone: methodTone(entryMethod(entry)),
      disabled: entry.protocol === "grpc",
      depth,
    };
  }

  const hasAny = $derived(savedIndex.length > 0);
  /** 分母只算能写进文件的接口，否则会出现「已选 15 / 17」永远凑不满。 */
  const total = $derived(exportable.length);
  const selectedIds = $derived(Object.keys(picked).filter((id) => picked[id]));
  const count = $derived(selectedIds.length);

  function folderState(ids) {
    if (!ids.length) return "none";
    let hit = 0;
    for (const id of ids) if (picked[id]) hit += 1;
    if (!hit) return "none";
    return hit === ids.length ? "all" : "mixed";
  }

  function setMany(ids, value) {
    const next = { ...picked };
    for (const id of ids) {
      if (value) next[id] = true;
      else delete next[id];
    }
    picked = next;
    onclearresult?.();
  }

  function toggleOne(id) {
    setMany([id], !picked[id]);
  }

  function toggleFolder(ids) {
    setMany(ids, folderState(ids) !== "all");
  }

  function toggleOpen(path) {
    opened = { ...opened, [path]: !opened[path] };
  }

  function selectAll() {
    picked = Object.fromEntries(exportable.map((entry) => [entry.id, true]));
    onclearresult?.();
  }

  function clearAll() {
    picked = {};
    onclearresult?.();
  }

  // 只在首次拿到接口列表时默认全选。
  // 不能用"picked 为空就全选"：用户点「清空」之后 picked 也是空的，
  // 那样会被立刻重新全选，清空按钮等于失效。
  let initialized = $state(false);
  $effect(() => {
    if (initialized || !savedIndex.length) return;
    initialized = true;
    picked = Object.fromEntries(exportable.map((entry) => [entry.id, true]));
  });

  /**
   * 丢掉已经不存在的接口 id。
   *
   * 弹窗开着的时候侧栏可能被改（导入、删除、dev 热重载换了数据），旧 id 留在
   * picked 里会让"已选"数字看着正常，点导出却一条也读不出来。
   */
  $effect(() => {
    const ids = new Set(savedIndex.map((entry) => entry.id));
    const valid = Object.keys(picked).filter((id) => ids.has(id));
    if (valid.length === Object.keys(picked).length) return;
    picked = Object.fromEntries(valid.map((id) => [id, true]));
  });

  $effect(() => {
    dialog?.showModal();
    return () => {
      if (dialog?.open) dialog.close();
    };
  });

  /** 三次态复选框：Svelte 只能设 attribute，混选必须写 DOM property。 */
  function tristate(node, mixed) {
    const apply = (value) => {
      node.indeterminate = Boolean(value);
    };
    apply(mixed);
    return { update: apply };
  }

  function close() {
    onclose?.();
  }

  function pickFamily(value) {
    if (family === value) return;
    target = value === "postman" ? "postman" : "openapi3";
    onclearresult?.();
  }

  function pickTarget(value) {
    if (target === value) return;
    target = value;
    onclearresult?.();
  }

  function pickEnvironment(value) {
    environmentId = value;
    onclearresult?.();
  }

  function submit() {
    if (!count || busy) return;
    onexport?.({
      target,
      syntax: target === "postman" ? "json" : syntax,
      requestIds: selectedIds,
      environmentId: environmentId || "",
    });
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
  <div class="modal modal--export" role="dialog" tabindex="-1" aria-modal="true" aria-labelledby="export-title">
    <h2 id="export-title">{t("exportCollectionTitle")}</h2>

    <section class="export-section" aria-labelledby="export-format-label">
      <span class="export-section-title" id="export-format-label">{t("exportFormat")}</span>
      <div class="export-formats" role="radiogroup" aria-labelledby="export-format-label">
        {#each formatFamilies as item (item.value)}
          <button
            class="export-format"
            class:is-active={family === item.value}
            type="button"
            role="radio"
            aria-checked={family === item.value}
            onclick={() => pickFamily(item.value)}
          >
            <span class="export-format-name">{item.label}</span>
            <span class="export-format-hint">{item.hint}</span>
          </button>
        {/each}
      </div>
      {#if family === "openapi"}
        <div class="export-subformats" role="radiogroup" aria-label={t("exportSpecVersion")}>
          <span class="hint">{t("exportSpecVersion")}</span>
          {#each openapiTargets as item (item.value)}
            <button
              class="export-syntax-item"
              class:is-active={target === item.value}
              type="button"
              role="radio"
              aria-checked={target === item.value}
              onclick={() => pickTarget(item.value)}
            >{item.label}</button>
          {/each}
        </div>
        <div class="export-syntax">
          <span class="hint">{t("exportFileSyntax")}</span>
          {#each ["json", "yaml"] as option (option)}
            <button
              class="export-syntax-item"
              class:is-active={syntax === option}
              type="button"
              aria-pressed={syntax === option}
              onclick={() => {
                syntax = option;
                onclearresult?.();
              }}
            >{option.toUpperCase()}</button>
          {/each}
        </div>
      {/if}
    </section>

    <section class="export-section export-section--scope" aria-labelledby="export-scope-label">
      <div class="export-section-head">
        <span class="export-section-title" id="export-scope-label">{t("exportSelectRequests")}</span>
        <span class="export-scope-tools">
          <span class="export-selected-chip">{t("exportSelectedCount", { count, total })}</span>
          <button class="link-btn" type="button" onclick={selectAll}>{t("exportSelectAll")}</button>
          <button class="link-btn" type="button" onclick={clearAll}>{t("exportClearSelection")}</button>
        </span>
      </div>

      {#if !hasAny}
        <p class="modal-error">{t("exportEmpty")}</p>
      {:else if !total}
        <p class="modal-error">{t("exportGrpcUnsupported")}</p>
      {:else}
        <div class="export-tree" role="tree" aria-label={t("exportSelectRequests")} aria-multiselectable="true">
          {#each rows as row (row.key)}
            {#if row.kind === "folder"}
              {@const state = folderState(row.ids)}
              <div
                class="export-row is-folder"
                role="treeitem"
                aria-level={row.depth + 1}
                aria-expanded={Boolean(opened[row.path])}
                aria-selected={state === "all"}
                style:--depth={row.depth}
              >
                {#if row.ids.length}
                  <label class="export-check">
                    <input
                      type="checkbox"
                      checked={state === "all"}
                      use:tristate={state === "mixed"}
                      onchange={() => toggleFolder(row.ids)}
                      aria-label={row.name}
                    />
                  </label>
                {:else}
                  <span class="export-check export-check--empty" aria-hidden="true"></span>
                {/if}
                <button
                  class="export-caret"
                  class:is-open={opened[row.path]}
                  type="button"
                  aria-label={opened[row.path] ? t("collapseFolder") : t("expandFolder")}
                  aria-expanded={Boolean(opened[row.path])}
                  onclick={() => toggleOpen(row.path)}
                >
                  <svg viewBox="0 0 10 10" width="9" height="9" fill="none" aria-hidden="true"
                    ><path d="M3.4 1.9 6.8 5l-3.4 3.1" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" /></svg
                  >
                </button>
                <button class="export-folder" type="button" onclick={() => toggleOpen(row.path)}>
                  <svg viewBox="0 0 14 12" width="18" height="15" fill="none" aria-hidden="true"
                    ><path
                      d="M1.5 2.4h3.2l1.1 1.4h6.7v5.6a1.2 1.2 0 0 1-1.2 1.2H2.7a1.2 1.2 0 0 1-1.2-1.2Z"
                      stroke="currentColor"
                      stroke-width="1.2"
                      stroke-linejoin="round"
                    /></svg
                  >
                  <span class="export-name">{row.name}</span>
                  <span class="export-count">{row.ids.length}</span>
                </button>
              </div>
            {:else}
              <div
                class="export-row"
                class:is-disabled={row.disabled}
                role="treeitem"
                aria-level={row.depth + 1}
                aria-selected={Boolean(picked[row.id])}
                aria-disabled={row.disabled}
                style:--depth={row.depth}
              >
                <label class="export-check">
                  <input
                    type="checkbox"
                    checked={Boolean(picked[row.id])}
                    disabled={row.disabled}
                    title={row.disabled ? t("exportGrpcUnsupported") : undefined}
                    onchange={() => toggleOne(row.id)}
                    aria-label={row.name}
                  />
                </label>
                <span class="method-tag is-{row.tone}">{row.method}</span>
                <span class="export-name">{row.name}</span>
              </div>
            {/if}
          {/each}
        </div>
      {/if}
    </section>

    <section class="export-section" aria-labelledby="export-env-label">
      <div class="export-section-head">
        <span class="export-section-title" id="export-env-label">{t("exportEnvironmentLabel")}</span>
      </div>
      <SelectMenu
        items={environmentItems}
        value={environmentId}
        placeholder={t("noEnvironment")}
        ariaLabel={t("exportEnvironmentLabel")}
        onchange={pickEnvironment}
      />
    </section>

    {#if result}
      <!-- 结果区高度固定（摘要一行 + 最多三行清单），超出内部滚动；
           这样提示出现/消失都不会改变弹窗高度。 -->
      <section class="export-result" aria-label={t("exportResultTitle")}>
        <p class="export-result-summary">
          <span>
            {#if result.exported}
              {t("exportResultSummary", { count: result.exported })}
              {result.delivery === "copied" ? t("exportDeliveryCopied") : t("exportDeliverySaved")}
            {:else}
              {t("exportResultNothing")}
            {/if}
          </span>
        </p>
        {#if result.skipped?.length}
          <ul class="export-result-list">
            {#each result.skipped as notice, index (index)}
              <li>
                <span class="import-notice-text">
                  {t(collectionNoticeKey(notice.code), { detail: notice.detail || "", path: notice.path || "" })}
                </span>
              </li>
            {/each}
          </ul>
        {/if}
      </section>
    {/if}

    <div class="modal-actions">
      <span class="grow"></span>
      <button class="btn btn-ghost" type="button" onclick={close}>
        <Icon name="cancel" />
        {t("close")}
      </button>
      <button class="btn btn-primary" type="button" disabled={!count || busy} onclick={submit}>
        <Icon name="export" />
        {t("exportCollection")} · {count}
      </button>
    </div>
  </div>
</dialog>
