<script>
  /**
   * 工作台根组件。
   *
   * 只做三件事：初始化、布局装配、全局快捷键与菜单。
   * 表单与渲染逻辑下沉到各面板组件，业务状态在 lib/store.js。
   *
   * 注意：store 里的 `state` 在组件内以 `appState` 引入。Svelte 5 把 `$state`
   * 当作 rune，直接用 `$state` 会与之冲突。
   */
  import { onMount } from "svelte";
  import { t as tStore, locale } from "./lib/i18n.js";
  import * as host from "./lib/host.js";
  import {
    applyImportPlan,
    buildCollectionExport,
    cancelImportPreview,
    clearHistory,
    connectWs,
    createFolder,
    deleteFolder,
    deleteSaved,
    discoverGrpc,
    folderDeleteStats,
    initialize,
    installStreamUnloadCleanup,
    invokeGrpc,
    layout as layoutStore,
    listFolders,
    moveFolder,
    moveSaved,
    newRequest,
    openHistory,
    openSaved,
    parseCollectionFile,
    patchHttp,
    refreshTranslator,
    removeGrpcProtoFile,
    saveCurrent,
    savedQuery,
    sendHttp,
    sendWsMessage,
    setActiveEnvironment,
    setHistoryRatio,
    setProtocol,
    setSavedQuery,
    setSplit,
    showToast,
    state as appState,
    toast as toastStore,
    toggleHistory,
    HISTORY_RATIO_MAX,
    HISTORY_RATIO_MIN,
  } from "./lib/store.js";
  import {
    COLLECTION_FILE_LIMIT,
    PROTOCOLS,
    SAVE_AS_SHORTCUT,
    SAVE_SHORTCUT,
    collectFolders,
    entryMethod,
    isCollectionFileName,
    methodTone,
    methodTokenIssue,
    normalizeMethod,
    normalizeFolder,
    protocolLabel,
    protocolTabLabel,
    protocolTone,
    resolveGrpcTemplates,
    resolveHttpTemplates,
    resolveWsTemplates,
    shouldShowMethod,
    suggestName,
    toSnapshot,
  } from "./lib/model.js";
  import SavedTree from "./components/SavedTree.svelte";
  import HistoryList from "./components/HistoryList.svelte";
  import HttpRequestBar from "./components/HttpRequestBar.svelte";
  import HttpPanel from "./components/HttpPanel.svelte";
  import GrpcRequestHead from "./components/GrpcRequestHead.svelte";
  import GrpcPanel from "./components/GrpcPanel.svelte";
  import WsRequestHead from "./components/WsRequestHead.svelte";
  import WsPanel from "./components/WsPanel.svelte";
  import ResponsePanel from "./components/ResponsePanel.svelte";
  import VariablesDialog from "./components/VariablesDialog.svelte";
  import ImportDialog from "./components/ImportDialog.svelte";
  import ExportDialog from "./components/ExportDialog.svelte";
  import SelectMenu from "./components/SelectMenu.svelte";
  import Icon from "./components/Icon.svelte";
  import Modal from "./components/Modal.svelte";

  const t = $derived($tStore);

  /** 当前模态框请求；null 表示不显示。 */
  let dialog = $state(null);
  /** 变量与环境弹窗是否打开。 */
  let variablesOpen = $state(false);
  /** 集合导出弹窗是否打开。 */
  let exportOpen = $state(false);
  /** 上一次导出的结果（含被跳过的请求）；null 表示还没导出。 */
  let exportResult = $state(null);
  /** 拖入侧栏的集合文件高亮。 */
  let importDropActive = $state(false);
  /** 轻提示元素；用来把提示提升到 top layer，避免被对话框遮罩盖住。 */
  let toastEl = $state(null);
  /** 浏览器文件选择器兜底（宿主没有 fileTransfer 时）。 */
  let collectionFileInput = $state(null);
  /** 新建菜单。 */
  let sideMenu = $state(null);
  /** 侧栏拖拽中的请求与指针位置；null 表示没有拖拽。 */
  let dragState = $state(null);
  let menuPosition = $state({ left: 8, top: 0 });
  /** 请求/响应分栏容器；null 表示还没挂载。 */
  let workspace = $state(null);
  /** 正在拖动分栏分隔条。 */
  let resizingSplit = $state(false);
  /** 正在拖动历史面板分隔条。 */
  let resizingHistory = $state(false);
  /** 两块列表的 DOM，拖动历史分隔条时用来换算比例。 */
  let savedListEl = $state(null);
  let historyListEl = $state(null);
  /** 拖动开始时的几何信息（可用高度、底边、指针到列表顶部的偏移）；null 表示没在拖。 */
  let historyDrag = null;

  /** 历史面板占比换算成 flex-grow：比例 r 对应 r/(1-r)，两块列表按权重分高度。 */
  const historyGrow = $derived(
    typeof $layoutStore.historyRatio === "number" ? $layoutStore.historyRatio / (1 - $layoutStore.historyRatio) : 1,
  );

  const title = $derived(
    $appState.activeName
      ? `${$appState.activeFolder ? `${$appState.activeFolder} / ` : ""}${$appState.activeName}`
      : t("untitled"),
  );

  /** 侧栏目录全集；显式依赖两个索引，导入/导出弹窗才能跟着目录变化更新。 */
  const allFolders = $derived(collectFolders($appState.folderIndex, $appState.savedIndex));

  /** 顶栏环境下拉：第一项表示"不使用环境"。 */
  const environmentItems = $derived.by(() => {
    const items = [{ value: "", label: t("noEnvironment") }];
    for (const env of $appState.variables.environments) items.push({ value: env.id, label: env.name });
    return items;
  });

  /** 当前请求里所有引用了但当前环境（含全局）没有定义的变量，用于顶栏告警。 */
  const missingVariables = $derived.by(() => {
    const s = $appState;
    const resolved =
      s.protocol === "grpc"
        ? resolveGrpcTemplates(s.grpc, s.variables)
        : s.protocol === "ws"
          ? resolveWsTemplates(s.ws, s.variables)
          : resolveHttpTemplates(s.http, s.variables);
    return resolved.missing;
  });

  function detectLocale(value) {
    return String(value ?? host.hostLocale()).toLowerCase().startsWith("zh") ? "zh" : "en";
  }

  onMount(() => {
    locale.set(detectLocale());

    void initialize().then(() => {
      // 先落语言再刷新翻译器：`initialize()` 期间宿主可能已经换过语言，
      // 顺序反过来会让状态层拿着旧语言的 t，清空提示之类的 store 文案就停在上一档。
      locale.set(detectLocale());
      refreshTranslator();
    });

    const onEnv = (event) => {
      const next = detectLocale(event.detail?.locale);
      if (next === $locale) return;
      locale.set(next);
      refreshTranslator();
    };
    window.addEventListener("dbx-plugin-env", onEnv);
    window.addEventListener("keydown", onKeydown);
    // 关标签页/刷新时尽力关掉会话，缩短服务端连接的残留时间（失败靠 TTL 兜底）。
    const disposeUnloadCleanup = installStreamUnloadCleanup();
    return () => {
      window.removeEventListener("dbx-plugin-env", onEnv);
      window.removeEventListener("keydown", onKeydown);
      disposeUnloadCleanup();
    };
  });

  $effect(() => {
    document.documentElement.lang = $locale === "zh" ? "zh-CN" : "en";
    document.title = t("appName");
  });

  // 提示出现时把它放进 top layer（popover），这样它永远在对话框之上。
  $effect(() => {
    void $toastStore;
    if (!toastEl) return;
    try {
      if (!toastEl.matches(":popover-open")) toastEl.showPopover();
    } catch {
      // 宿主内核太旧、不支持 popover 时保持普通定位：仍然可见，只是可能被遮罩压暗。
    }
  });

  // -------------------------------------------------------------------------
  // 新建菜单
  // -------------------------------------------------------------------------

  /** 打开一个锚定在按钮下方的菜单；再次点同一个按钮就收起。 */
  function showMenu(anchor, items) {
    if (sideMenu?.anchor === anchor) {
      sideMenu = null;
      return;
    }
    const rect = anchor?.getBoundingClientRect();
    menuPosition = {
      left: Math.max(8, Math.min(rect?.left ?? 8, window.innerWidth - 220)),
      top: (rect?.bottom ?? 0) + 4,
    };
    sideMenu = { anchor, items };
  }

  /** 目录行上的「+」：只做新建，导入/导出放在侧栏顶部的那一个菜单里。 */
  function openNewMenu(folder, anchor) {
    const target = normalizeFolder(folder);
    showMenu(anchor, [
      { label: t("newRequest"), run: () => newRequest(target) },
      { label: target ? t("newSubfolder") : t("newFolder"), run: () => askFolderName(target) },
    ]);
  }

  /** 侧栏顶部「+」：只负责新建。 */
  function openCreateMenu(anchor) {
    showMenu(anchor, [
      { label: t("newRequest"), run: () => newRequest("") },
      { label: t("newFolder"), run: () => askFolderName("") },
    ]);
  }

  /**
   * 侧栏顶部「⋮」：接口的导入 / 导出。
   *
   * 和「+」分开，是因为"新建"和"整份导入导出"不是一类操作，混在一个菜单里
   * 用户分不清哪个是新建、哪个是对整个侧栏生效的。
   */
  function openCollectionMenu(anchor) {
    showMenu(anchor, [
      { label: t("importCollectionTitle"), run: () => onImportClick() },
      {
        label: t("exportCollectionTitle"),
        disabled: !$appState.savedIndex.length,
        run: () => {
          exportResult = null;
          exportOpen = true;
        },
      },
    ]);
  }

  function closeNewMenu() {
    sideMenu = null;
  }

  function onOutsidePointerDown(event) {
    if (!sideMenu) return;
    if (document.getElementById("side-menu")?.contains(event.target)) return;
    if (sideMenu.anchor?.contains(event.target)) return;
    closeNewMenu();
  }

  $effect(() => {
    if (!sideMenu) return;
    document.addEventListener("mousedown", onOutsidePointerDown, true);
    document.addEventListener("scroll", closeNewMenu, true);
    window.addEventListener("resize", closeNewMenu);
    return () => {
      document.removeEventListener("mousedown", onOutsidePointerDown, true);
      document.removeEventListener("scroll", closeNewMenu, true);
      window.removeEventListener("resize", closeNewMenu);
    };
  });

  // -------------------------------------------------------------------------
  // 模态框
  // -------------------------------------------------------------------------

  function askFolderName(parent) {
    dialog = {
      kind: "folder",
      title: t("newFolderTitle"),
      input: true,
      inputLabel: t("newFolderLabel"),
      placeholder: t("folderNamePlaceholder"),
      confirmLabel: t("create"),
      confirmIcon: "plus",
      validate: (value) => (value.name ? "" : t("needFolderName")),
      parent: normalizeFolder(parent),
    };
  }

  /**
   * 「自定义方法」：下拉里只列常用动词，PROPFIND、PURGE 这类要手输。
   *
   * 需要用户输入，所以按仓库约定交给 App 的模态框收集，而不是让请求行组件弹窗。
   */
  function askCustomMethod() {
    dialog = {
      kind: "method",
      title: t("customMethodTitle"),
      input: true,
      inputLabel: t("customMethodLabel"),
      inputValue: $appState.http.method,
      placeholder: t("customMethodPlaceholder"),
      confirmLabel: t("apply"),
      confirmIcon: "check",
      validate: (value) => {
        const issue = methodTokenIssue(value.name);
        if (issue === "empty") return t("needHttpMethod");
        if (issue === "invalid") return t("invalidHttpMethod");
        return "";
      },
    };
  }

  async function onDialogResolve(result) {
    const pending = dialog;
    dialog = null;
    if (!pending || result === null || result === false) return;

    switch (pending.kind) {
      case "folder":
        await createFolder(pending.parent, result.name);
        break;
      case "method":
        patchHttp({ method: normalizeMethod(result.name) });
        break;
      case "save":
        await saveCurrent({ name: result.name, folder: result.folder }, pending.asNew);
        break;
      case "confirm-delete":
        await deleteSaved(pending.id);
        break;
      case "confirm-delete-folder":
        await deleteFolder(pending.path);
        break;
      case "confirm-clear-history":
        await clearHistory();
        break;
      case "confirm-remove-proto": {
        const remaining = $appState.grpc.protoFiles.filter((file) => file.name !== pending.name).length;
        removeGrpcProtoFile(pending.name);
        // 剩下的文件重新解析一次：缺依赖会解析失败，界面已把缺的文件点名列出。
        if (remaining) void discoverGrpc();
        break;
      }
      default:
        break;
    }
  }

  function save(asNew) {
    const s = $appState;
    // 已有归属且不是「另存为」时直接覆盖，不再打扰用户填名称。
    if (!asNew && s.activeSavedId && s.activeName) {
      void saveCurrent({ name: s.activeName, folder: s.activeFolder }, false);
      return;
    }
    dialog = {
      kind: "save",
      asNew,
      title: asNew ? t("saveAsTitle") : t("savePromptTitle"),
      input: true,
      inputLabel: t("requestNameLabel"),
      inputValue: s.activeName || suggestName(toSnapshot(s), t("untitled")),
      placeholder: t("savePromptPlaceholder"),
      folder: true,
      folderLabel: t("saveLocationLabel"),
      folderValue: s.activeFolder || "",
      folders: listFolders(),
      confirmLabel: t("save"),
      confirmIcon: "save",
      validate: (value, context) => {
        if (!value.name) return t("needName");
        if (context.creatingFolder && !value.folder) return t("needFolderName");
        return "";
      },
    };
  }

  function confirmDelete(id) {
    const entry = $appState.savedIndex.find((item) => item.id === id);
    dialog = {
      kind: "confirm-delete",
      id,
      title: t("deleteTitle"),
      message: t("deleteMessage", { name: entry?.name || t("untitled") }),
      confirmLabel: t("delete"),
      confirmIcon: "trash",
      danger: true,
    };
  }

  function confirmDeleteFolder(path) {
    const stats = folderDeleteStats(path);
    dialog = {
      kind: "confirm-delete-folder",
      path,
      title: t("deleteFolderTitle"),
      message: t("deleteFolderMessage", { name: path, requests: stats.requests, folders: stats.folders }),
      confirmLabel: t("delete"),
      confirmIcon: "trash",
      danger: true,
    };
  }

  /**
   * 删除被其他文件 import 的 proto 之前确认。
   *
   * 这类删除会让整批编译失败，且失败点看起来像是"被 import 的文件坏了"，
   * 所以把后果和被牵连的文件一起说清楚。
   */
  function confirmRemoveProtoFile(name, dependents) {
    dialog = {
      kind: "confirm-remove-proto",
      name,
      title: t("protoRemoveTitle"),
      message: t("protoRemoveMessage", { name, files: dependents.join(t("listSeparator")) }),
      confirmLabel: t("delete"),
      confirmIcon: "trash",
      danger: true,
    };
  }

  function confirmClearHistory() {
    if (!$appState.historyIndex.length) return;
    dialog = {
      kind: "confirm-clear-history",
      title: t("clearHistoryTitle"),
      message: t("clearHistoryMessage"),
      confirmLabel: t("clear"),
      confirmIcon: "trash",
      danger: true,
    };
  }

  // -------------------------------------------------------------------------
  // 集合导入 / 导出
  // -------------------------------------------------------------------------

  function readFileText(file) {
    if (typeof file.text === "function") return file.text();
    return new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result ?? ""));
      reader.onerror = () => reject(reader.error || new Error("read failed"));
      reader.readAsText(file);
    });
  }

  /** 把浏览器 File 列表读成 sidecar 需要的 { name, content } 结构。 */
  async function entriesFromFiles(files) {
    const entries = [];
    for (const file of files) {
      // 只读第一份：目标目录与冲突策略是单份集合的语义，多份一起导入会含糊。
      if (entries.length) break;
      if (!isCollectionFileName(file.name)) {
        entries.push({ name: file.name, content: "", error: "type" });
        continue;
      }
      if (Number(file.size) > COLLECTION_FILE_LIMIT) {
        entries.push({ name: file.name, content: "", error: "size" });
        continue;
      }
      try {
        entries.push({ name: file.name, content: await readFileText(file) });
      } catch {
        entries.push({ name: file.name, content: "", error: "unreadable" });
      }
    }
    return entries;
  }

  /**
   * 导入入口。
   *
   * announce 为 true 时（用户主动点导入/选文件）对不支持的扩展名给出提示；
   * 拖放通道保持静默，因为同一个拖放事件也会递给 .proto 导入，不能替它报错。
   */
  async function importEntries(entries, { announce = false } = {}) {
    const candidate = (Array.isArray(entries) ? entries : []).find((entry) => isCollectionFileName(entry?.name));
    if (!candidate) {
      if (announce) {
        showToast(t("collectionUnsupportedFile", { name: entries?.[0]?.name || "" }), "warn");
      }
      return;
    }
    await parseCollectionFile(candidate);
  }

  async function onImportClick() {
    if (host.canPickFiles()) {
      try {
        const picked = await host.pickTextFiles({ multiple: false });
        if (picked) {
          if (picked.length) await importEntries(picked, { announce: true });
          return;
        }
      } catch {
        // 宿主文件对话框不可用时退回 <input type="file">。
      }
    }
    if (collectionFileInput) collectionFileInput.value = "";
    collectionFileInput?.click();
  }

  async function onCollectionFileInput(event) {
    const input = event.currentTarget;
    const files = [...(input.files || [])];
    input.value = "";
    if (!files.length) return;
    await importEntries(await entriesFromFiles(files), { announce: true });
  }

  function hasFiles(event) {
    const types = event.dataTransfer?.types;
    return types ? [...types].includes("Files") : false;
  }

  function onSidebarDragOver(event) {
    if (!hasFiles(event)) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = "copy";
    importDropActive = true;
  }

  function onSidebarDragLeave(event) {
    if (event.currentTarget.contains(event.relatedTarget)) return;
    importDropActive = false;
  }

  async function onSidebarDrop(event) {
    if (!hasFiles(event)) return;
    event.preventDefault();
    importDropActive = false;
    await importEntries(await entriesFromFiles([...(event.dataTransfer?.files || [])]));
  }

  // 桌面宿主会接管系统拖放，DOM drop 收不到文件；两条通道都接上。
  $effect(() => {
    const off = host.onTextFileDrop(
      (files) => {
        void importEntries(files);
      },
      { maxBytes: COLLECTION_FILE_LIMIT },
    );
    return () => off?.();
  });

  async function onExport(options) {
    const result = await buildCollectionExport(options);
    // 弹窗保持打开：跳过项与警告要能被看到，用户自己决定什么时候关。
    if (result) exportResult = result;
  }

  // -------------------------------------------------------------------------
  // 快捷键
  // -------------------------------------------------------------------------

  // -------------------------------------------------------------------------
  // 请求 / 响应分栏
  // -------------------------------------------------------------------------

  function onSplitterMove(event) {
    if (!resizingSplit || !workspace) return;
    const rect = workspace.getBoundingClientRect();
    if (rect.width <= 0) return;
    setSplit((event.clientX - rect.left) / rect.width);
  }

  function onSplitterDown(event) {
    if (event.button !== 0) return;
    event.preventDefault();
    resizingSplit = true;
    try {
      event.currentTarget.setPointerCapture?.(event.pointerId);
    } catch {
      // 指针捕获失败时仍可用键盘调整，不影响布局。
    }
  }

  function onSplitterUp(event) {
    if (!resizingSplit) return;
    resizingSplit = false;
    try {
      event.currentTarget.releasePointerCapture?.(event.pointerId);
    } catch {
      // 指针可能已经释放，忽略即可。
    }
  }

  /** 分隔条支持方向键微调，键盘用户不必拖拽。 */
  function onSplitterKeydown(event) {
    const step = event.shiftKey ? 0.1 : 0.02;
    if (event.key === "ArrowLeft") {
      event.preventDefault();
      setSplit($layoutStore.split - step);
    } else if (event.key === "ArrowRight") {
      event.preventDefault();
      setSplit($layoutStore.split + step);
    } else if (event.key === "Home") {
      event.preventDefault();
      setSplit(0.5);
    }
  }

  // -------------------------------------------------------------------------
  // 历史面板高度
  // -------------------------------------------------------------------------

  function onHistorySplitterDown(event) {
    if (event.button !== 0) return;
    const savedRect = savedListEl?.getBoundingClientRect();
    const historyRect = historyListEl?.getBoundingClientRect();
    if (!savedRect || !historyRect) return;
    event.preventDefault();
    // 两块列表的底边在分栏里是固定的，拖拽只需把"列表顶部"对到指针上；
    // offset 是分隔条到历史列表顶部的距离（标题高度），拖拽期间保持不变。
    historyDrag = {
      free: savedRect.height + historyRect.height,
      bottom: historyRect.bottom,
      offset: historyRect.top - event.clientY,
    };
    resizingHistory = true;
    try {
      event.currentTarget.setPointerCapture?.(event.pointerId);
    } catch {
      // 指针捕获失败时仍可用键盘调整，不影响布局。
    }
  }

  function onHistorySplitterMove(event) {
    if (!resizingHistory || !historyDrag || historyDrag.free <= 0) return;
    const target = historyDrag.bottom - (event.clientY + historyDrag.offset);
    setHistoryRatio(target / historyDrag.free);
  }

  function onHistorySplitterUp(event) {
    if (!resizingHistory) return;
    resizingHistory = false;
    historyDrag = null;
    try {
      event.currentTarget.releasePointerCapture?.(event.pointerId);
    } catch {
      // 指针可能已经释放，忽略即可。
    }
  }

  /** 键盘调整的起点：还没拖过时按当前实际高度换算。 */
  function currentHistoryRatio() {
    const ratio = $layoutStore.historyRatio;
    if (typeof ratio === "number") return ratio;
    const savedRect = savedListEl?.getBoundingClientRect();
    const historyRect = historyListEl?.getBoundingClientRect();
    const free = (savedRect?.height ?? 0) + (historyRect?.height ?? 0);
    return free > 0 && historyRect ? historyRect.height / free : 0.35;
  }

  function onHistorySplitterKeydown(event) {
    if (event.key !== "ArrowUp" && event.key !== "ArrowDown") return;
    event.preventDefault();
    const step = event.shiftKey ? 0.08 : 0.02;
    setHistoryRatio(currentHistoryRatio() + (event.key === "ArrowUp" ? step : -step));
  }

  // 指针捕获失败时，指针可能在分隔条外抬起；用窗口监听兜底收尾，避免全局拖拽光标卡住。
  $effect(() => {
    if (!resizingHistory) return;
    const stop = () => {
      resizingHistory = false;
      historyDrag = null;
    };
    window.addEventListener("pointerup", stop);
    window.addEventListener("pointercancel", stop);
    return () => {
      window.removeEventListener("pointerup", stop);
      window.removeEventListener("pointercancel", stop);
    };
  });

  // 搜索结果依赖已保存的接口；接口被删光后输入框随之隐藏，搜索词也要清掉，
  // 否则之后新保存的接口会莫名其妙被旧条件过滤。
  $effect(() => {
    if ($appState.savedIndex.length === 0 && $savedQuery) setSavedQuery("");
  });

  function onKeydown(event) {
    if (event.key === "Escape") {
      if (!sideMenu) return;
      event.preventDefault();
      closeNewMenu();
      return;
    }
    if (!(event.metaKey || event.ctrlKey) || event.altKey) return;

    const key = event.key.toLowerCase();
    if (key === "s") {
      event.preventDefault();
      if (dialog) return;
      closeNewMenu();
      save(event.shiftKey);
      return;
    }
    if (key === "enter") {
      event.preventDefault();
      if ($appState.protocol === "http") void sendHttp();
      else if ($appState.protocol === "ws") {
        // 未连接时直接连接：与 HTTP「没发出去就发」的心智保持一致。
        if ($appState.stream.state === "open") void sendWsMessage();
        else if ($appState.stream.state !== "connecting" && $appState.stream.state !== "closing") void connectWs();
      } else void invokeGrpc();
    }
  }
</script>

{#if !host.available}
  <div class="app app--degraded">
    <p>{t("hostUnavailable")}</p>
  </div>
{:else}
  <div class="app" class:is-dragging={dragState !== null} class:is-resizing-history={resizingHistory}>
    <aside
      class="sidebar"
      class:is-drop-target={importDropActive}
      ondragover={onSidebarDragOver}
      ondragleave={onSidebarDragLeave}
      ondrop={onSidebarDrop}
    >
      <div class="brand">
        <svg class="brand-icon" viewBox="0 0 48 48" fill="none" aria-hidden="true">
          <rect width="48" height="48" rx="12" fill="#2563EB" />
          <path d="M17 17l-7 7 7 7" stroke="#FFFFFF" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" />
          <path d="M31 17l7 7-7 7" stroke="#FFFFFF" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" />
          <circle cx="24" cy="24" r="3" fill="#FFFFFF" />
        </svg>
        <div class="brand-copy">
          <div class="brand-name">{t("appName")}</div>
          <div class="brand-tagline">{t("tagline")}</div>
        </div>
      </div>

      <div class="side-head">
        <span>{t("saved")}</span>
        <span class="side-head-actions">
          <button
            class="icon-btn"
            type="button"
            aria-haspopup="menu"
            aria-expanded={Boolean(sideMenu)}
            aria-label={t("newAction")}
            title={t("newAction")}
            onclick={(event) => openCreateMenu(event.currentTarget)}
          >
            <svg viewBox="0 0 13 13" width="13" height="13" fill="none" aria-hidden="true"
              ><path d="M6.5 2.9v7.2M2.9 6.5h7.2" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" /></svg
            >
          </button>
          <button
            class="icon-btn"
            type="button"
            aria-haspopup="menu"
            aria-expanded={Boolean(sideMenu)}
            aria-label={t("importExportAction")}
            title={t("importExportAction")}
            onclick={(event) => openCollectionMenu(event.currentTarget)}
          >
            <svg viewBox="0 0 14 14" width="14" height="14" fill="none" aria-hidden="true"
              ><circle cx="7" cy="2.9" r="1.2" fill="currentColor" /><circle cx="7" cy="7" r="1.2" fill="currentColor"
              /><circle cx="7" cy="11.1" r="1.2" fill="currentColor" /></svg
            >
          </button>
        </span>
      </div>
      {#if $appState.savedIndex.length > 0}
        <div class="side-search" role="search">
          <span class="side-search-icon" aria-hidden="true">
            <svg viewBox="0 0 14 14" width="12" height="12" fill="none"
              ><circle cx="6.2" cy="6.2" r="4" stroke="currentColor" stroke-width="1.5" /><path
                d="M9.2 9.2L12.2 12.2"
                stroke="currentColor"
                stroke-width="1.5"
                stroke-linecap="round"
              /></svg
            >
          </span>
          <input
            class="side-search-input"
            type="search"
            value={$savedQuery}
            placeholder={t("searchSavedPlaceholder")}
            aria-label={t("searchSavedPlaceholder")}
            oninput={(event) => setSavedQuery(event.currentTarget.value)}
            onkeydown={(event) => {
              // Esc 清空搜索；没有搜索词时留给全局快捷键处理。
              if (event.key !== "Escape" || !$savedQuery) return;
              event.preventDefault();
              event.stopPropagation();
              setSavedQuery("");
            }}
          />
          {#if $savedQuery}
            <button
              class="icon-btn side-search-clear"
              type="button"
              title={t("searchSavedClear")}
              aria-label={t("searchSavedClear")}
              onclick={() => setSavedQuery("")}
            >
              <svg viewBox="0 0 13 13" width="12" height="12" fill="none" aria-hidden="true"
                ><path d="M3.2 3.2l6.6 6.6M9.8 3.2l-6.6 6.6" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" /></svg
              >
            </button>
          {/if}
        </div>
      {/if}
      <div class="side-list" class:is-searching={$savedQuery.trim().length > 0} bind:this={savedListEl}>
        <SavedTree
          {t}
          savedIndex={$appState.savedIndex}
          folderIndex={$appState.folderIndex}
          activeSavedId={$appState.activeSavedId}
          onopen={(id) => void openSaved(id)}
          onadd={(folder, anchor) => openNewMenu(folder, anchor)}
          onmoverequest={(id, folder) => void moveSaved(id, folder)}
          onmovefolder={(path, parent) => void moveFolder(path, parent)}
          ondelete={(id) => confirmDelete(id)}
          ondeletefolder={(path) => confirmDeleteFolder(path)}
          onDragChange={(next) => (dragState = next)}
        />
      </div>

      {#if !$layoutStore.historyCollapsed && $appState.historyIndex.length > 0}
        <!-- 分隔条是可用方向键调整的 widget：和请求/响应分栏一样用 slider 角色暴露当前占比。 -->
        <div
          class="side-splitter"
          role="slider"
          aria-orientation="vertical"
          aria-label={t("resizeHistory")}
          title={t("resizeHistory")}
          aria-valuemin={Math.round(HISTORY_RATIO_MIN * 100)}
          aria-valuemax={Math.round(HISTORY_RATIO_MAX * 100)}
          aria-valuenow={Math.round(($layoutStore.historyRatio ?? 0.35) * 100)}
          tabindex="0"
          onpointerdown={onHistorySplitterDown}
          onpointermove={onHistorySplitterMove}
          onpointerup={onHistorySplitterUp}
          onpointercancel={onHistorySplitterUp}
          onkeydown={onHistorySplitterKeydown}
        ></div>
      {/if}
      <div class="side-head side-head--history">
        <!-- 标题本身是折叠开关：历史一多，目录树只剩一行可见。 -->
        <button
          class="side-head-toggle"
          type="button"
          aria-expanded={!$layoutStore.historyCollapsed}
          aria-controls="history-list"
          title={$layoutStore.historyCollapsed ? t("expandHistory") : t("collapseHistory")}
          onclick={toggleHistory}
        >
          <span class="side-head-chevron">
            <svg viewBox="0 0 12 12" width="10" height="10" fill="none" aria-hidden="true"
              ><path
                d="M3 4.5L6 7.5L9 4.5"
                stroke="currentColor"
                stroke-width="1.6"
                stroke-linecap="round"
                stroke-linejoin="round"
              /></svg
            >
          </span>
          <span>{t("history")}</span>
          {#if $appState.historyIndex.length}
            <span class="side-head-count">{$appState.historyIndex.length}</span>
          {/if}
        </button>
        <button class="link-btn" type="button" onclick={confirmClearHistory}>{t("clear")}</button>
      </div>
      {#if !$layoutStore.historyCollapsed}
        <div
          class="side-list side-list--history"
          class:is-sized={typeof $layoutStore.historyRatio === "number" && $appState.historyIndex.length > 0}
          style:--history-grow={historyGrow}
          id="history-list"
          bind:this={historyListEl}
        >
          <HistoryList {t} historyIndex={$appState.historyIndex} onopen={(id) => void openHistory(id)} />
        </div>
      {/if}
      <div class="side-foot hint">{$appState.storageAvailable ? "" : t("storageUnavailable")}</div>
    </aside>

    <main class="main">
      <header class="topbar">
        <div class="segmented" role="tablist">
          {#each PROTOCOLS as protocol (protocol)}
            <button
              class="seg-btn"
              class:is-active={$appState.protocol === protocol}
              type="button"
              role="tab"
              aria-selected={$appState.protocol === protocol}
              onclick={() => setProtocol(protocol)}
            >
              {protocolTabLabel(protocol)}
            </button>
          {/each}
        </div>
        <div class="topbar-title">{title}</div>
        <div class="topbar-actions">
          <!-- 环境下拉同时是「管理变量」入口：省掉一个常驻按钮，也让变量和环境在
               概念上绑在一起。 -->
          <div
            class="topbar-env"
            class:is-invalid={missingVariables.length > 0}
            title={missingVariables.length
              ? t("variablesMissingTooltip", { names: missingVariables.join(t("listSeparator")) })
              : undefined}
          >
            <SelectMenu
              items={environmentItems}
              value={$appState.variables.activeEnvironmentId}
              placeholder={t("noEnvironment")}
              ariaLabel={t("environment")}
              actionLabel={t("manageVariables")}
              onaction={() => (variablesOpen = true)}
              onchange={(value) => setActiveEnvironment(value)}
            />
          </div>
          <button
            class="btn btn-ghost btn-sm"
            type="button"
            title={t("saveAsHint", { shortcut: SAVE_AS_SHORTCUT })}
            onclick={() => save(true)}
          >
            <Icon name="copy" />
            {t("saveAs")}
          </button>
          <button
            class="btn btn-secondary btn-sm"
            type="button"
            title={t("saveHint", { shortcut: SAVE_SHORTCUT })}
            onclick={() => save(false)}
          >
            <Icon name="save" />
            {t("save")}
          </button>
        </div>
      </header>

      <!-- 接口信息（方法 / URL / 目标 / 描述来源）占满整行，下面才是编辑器和响应栏的分栏。 -->
      <div class="request-head">
        {#if $appState.protocol === "http"}
          <HttpRequestBar
            {t}
            http={$appState.http}
            sending={$appState.sending}
            streamActive={Boolean($appState.stream.id)}
            canceling={$appState.canceling}
            download={$appState.download}
            oncustommethod={askCustomMethod}
          />
        {:else if $appState.protocol === "ws"}
          <WsRequestHead {t} ws={$appState.ws} stream={$appState.stream} />
        {:else}
          <GrpcRequestHead
            {t}
            grpc={$appState.grpc}
            stream={$appState.stream}
            sending={$appState.sending}
            discovering={$appState.discovering}
            canceling={$appState.canceling}
            onconfirmremove={confirmRemoveProtoFile}
          />
        {/if}
      </div>

      <div class="workspace" class:is-resizing={resizingSplit} bind:this={workspace} style:--split={$layoutStore.split}>
        <section class="editor">
          {#if $appState.protocol === "http"}
            <HttpPanel
              {t}
              http={$appState.http}
              defaultTimeout={$appState.settings.httpTimeoutMs}
              bodyIssue={$appState.bodyIssue}
            />
          {:else if $appState.protocol === "ws"}
            <WsPanel
              {t}
              ws={$appState.ws}
              stream={$appState.stream}
              defaultTimeout={$appState.settings.httpTimeoutMs}
            />
          {:else}
            <GrpcPanel
              {t}
              grpc={$appState.grpc}
              stream={$appState.stream}
              sending={$appState.sending}
              defaultTimeout={$appState.settings.grpcTimeoutMs}
            />
          {/if}
        </section>

        <!-- 分隔条是可用方向键调整的 widget：用 slider 角色向读屏器暴露"当前比例"。 -->
        <div
          class="splitter"
          role="slider"
          aria-orientation="horizontal"
          aria-label={t("splitPanes")}
          title={t("splitPanes")}
          aria-valuemin="25"
          aria-valuemax="75"
          aria-valuenow={Math.round($layoutStore.split * 100)}
          tabindex="0"
          onpointerdown={onSplitterDown}
          onpointermove={onSplitterMove}
          onpointerup={onSplitterUp}
          onpointercancel={onSplitterUp}
          onkeydown={onSplitterKeydown}
        ></div>

        <ResponsePanel
          {t}
          response={$appState.response}
          responseTab={$appState.responseTab}
          protocol={$appState.protocol}
          stream={$appState.stream}
          canceling={$appState.canceling}
          download={$appState.download}
          canDownload={host.canSaveFiles()}
        />
      </div>
    </main>
  </div>
{/if}

{#if sideMenu}
  <div id="side-menu" class="side-menu" role="menu" style:left={`${menuPosition.left}px`} style:top={`${menuPosition.top}px`}>
    {#each sideMenu.items as item, index (item.separator ? `sep-${index}` : item.label)}
      {#if item.separator}
        <div class="side-menu-sep" role="separator"></div>
      {:else}
        <button
          class="side-menu-item"
          type="button"
          role="menuitem"
          disabled={Boolean(item.disabled)}
          onclick={() => {
            if (item.disabled) return;
            closeNewMenu();
            void item.run();
          }}
        >
          <span>{item.label}</span>
          {#if item.hint}
            <span class="side-menu-hint">{item.hint}</span>
          {/if}
        </button>
      {/if}
    {/each}
  </div>
{/if}

{#if $appState.importPreview}
  <ImportDialog
    {t}
    preview={$appState.importPreview}
    folders={allFolders}
    busy={$appState.importing}
    onconfirm={(options) => void applyImportPlan(options)}
    oncancel={cancelImportPreview}
  />
{/if}

{#if exportOpen}
  <ExportDialog
    {t}
    folders={allFolders}
    savedIndex={$appState.savedIndex}
    environments={$appState.variables.environments}
    globals={$appState.variables.globals}
    activeEnvironmentId={$appState.variables.activeEnvironmentId}
    busy={$appState.exporting}
    result={exportResult}
    onexport={onExport}
    onclearresult={() => (exportResult = null)}
    onclose={() => {
      exportOpen = false;
      exportResult = null;
    }}
  />
{/if}

{#if variablesOpen}
  <VariablesDialog
    {t}
    variables={$appState.variables}
    activeEnvironmentId={$appState.variables.activeEnvironmentId}
    onclose={() => (variablesOpen = false)}
  />
{/if}

{#if dialog}
  <Modal
    {t}
    title={dialog.title}
    message={dialog.message || ""}
    input={Boolean(dialog.input)}
    inputLabel={dialog.inputLabel || ""}
    inputValue={dialog.inputValue || ""}
    placeholder={dialog.placeholder || ""}
    folder={Boolean(dialog.folder)}
    folderLabel={dialog.folderLabel || ""}
    folderValue={dialog.folderValue || ""}
    folders={dialog.folders || []}
    confirmLabel={dialog.confirmLabel || ""}
    confirmIcon={dialog.confirmIcon || "check"}
    danger={Boolean(dialog.danger)}
    validate={dialog.validate || null}
    onresolve={onDialogResolve}
  />
{/if}

<input
  class="hidden-input"
  type="file"
  accept=".json,.yaml,.yml,application/json"
  bind:this={collectionFileInput}
  onchange={onCollectionFileInput}
  aria-hidden="true"
  tabindex="-1"
/>

{#if $toastStore}
  <!-- popover 让提示进入浏览器的 top layer：showModal() 打开的对话框也在 top layer，
       普通 z-index 压不过它，提示会被遮罩层盖住、变得又暗又模糊。 -->
  <div
    class="toast toast--{$toastStore.tone}"
    role="status"
    popover="manual"
    bind:this={toastEl}
  >{$toastStore.message}</div>
{/if}

<!-- 拖拽拖影：渲染在 App 顶层，脱离侧栏列表的 overflow 裁切。 -->
{#if dragState}
  <div
    class="drag-ghost"
    class:is-folder={dragState.kind === "folder"}
    class:is-over-target={dragState.overTarget}
    style:left={`${dragState.x}px`}
    style:top={`${dragState.y}px`}
    aria-hidden="true"
  >
    {#if dragState.kind === "folder"}
      <span class="folder-icon">
        <svg viewBox="0 0 16 16" width="12" height="12" fill="none" aria-hidden="true"
          ><path
            d="M2.5 4.5A1.5 1.5 0 0 1 4 3h2.4l1.2 1.6H12a1.5 1.5 0 0 1 1.5 1.5v5.4A1.5 1.5 0 0 1 12 13H4a1.5 1.5 0 0 1-1.5-1.5z"
            stroke="currentColor"
            stroke-width="1.3"
            stroke-linejoin="round"
          /></svg
        >
      </span>
      <span class="drag-ghost-name">{dragState.name}</span>
    {:else}
      <span class="proto-badge is-{protocolTone(dragState.item.protocol)}"
        >{protocolLabel(dragState.item.protocol)}</span
      >
      {#if shouldShowMethod(dragState.item)}
        <span class="method-tag is-{methodTone(entryMethod(dragState.item))}">{entryMethod(dragState.item)}</span>
      {/if}
      <span class="drag-ghost-name">{dragState.item.name || t("untitled")}</span>
    {/if}
  </div>
{/if}
