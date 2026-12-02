import { writable, get } from "svelte/store";
import * as host from "./host.js";
import { translator } from "./i18n.js";
import { appendTimeline, clearTimeline, createStreamState, relativeAt, sseEndText, wsEndText } from "./stream.js";
import {
  activeEnvironment,
  activeVariables,
  applySnapshot,
  blankFormRow,
  blankKV,
  blankVariable,
  BRIDGE_BODY_LIMIT,
  buildBodyParams,
  buildHeaders,
  buildRequestUrl,
  byteLength,
  clampNumber,
  collectFolders,
  COLLECTION_FILE_LIMIT,
  COLLECTION_REQUEST_LIMIT,
  defaultGrpc,
  defaultHttp,
  defaultSettings,
  defaultWs,
  defaultVariables,
  describeErrorKind,
  DOWNLOAD_CHUNK_DEFAULT,
  DOWNLOAD_FALLBACK_NAME,
  DOWNLOAD_READ_TIMEOUT_MS,
  DRAFT_LIMIT,
  enabledEntries,
  envFileText,
  errorMessage,
  fileNameFromUrl,
  fitHistoryPayload,
  folderAncestors,
  folderParent,
  formatBytes,
  formFileEntries,
  GRPC_TIMEOUT_DEFAULT,
  guessContentType,
  HISTORY_LIMIT,
  HTTP_TIMEOUT_DEFAULT,
  httpContentType,
  IMPORT_TOTAL_LIMIT,
  jsonIssue,
  MULTIPART_FILE_COUNT_LIMIT,
  MULTIPART_TOTAL_LIMIT,
  MULTIPART_UPLOAD_CHUNK,
  multipartTotalBytes,
  normalizeBodyType,
  normalizeFolder,
  normalizeSettings,
  normalizeVariables,
  parseEnvFile,
  parsePostmanEnvironment,
  planFormFiles,
  postmanEnvironmentJson,
  PROTO_FILE_COUNT_LIMIT,
  PROTO_FILE_LIMIT,
  PROTO_TOTAL_LIMIT,
  normalizeSubprotocols,
  requestMethod,
  resolveGrpcTemplates,
  resolveHttpTemplates,
  resolveWsTemplates,
  safeFileName,
  SAVE_LIMIT,
  STREAM_DURATION_DEFAULT,
  STREAM_DURATION_MAX,
  STREAM_DURATION_MIN,
  STREAM_IDLE_DEFAULT,
  STREAM_IDLE_MAX,
  STREAM_IDLE_MIN,
  STREAM_WAIT_DEFAULT,
  STREAM_WAIT_MAX,
  STREAM_WAIT_MIN,
  summarize,
  TIMEOUT_MAX,
  toSnapshot,
  truncate,
  uid,
  VARIABLE_COUNT_LIMIT,
  VARIABLE_VALUE_LIMIT,
  variablesBudgetIssue,
  variableNameIssue,
  variableRowsIssue,
  WS_MESSAGE_LIMIT,
  WS_TIMEOUT_DEFAULT,
} from "./model.js";
import { responseText } from "./format.js";

/**
 * 应用状态仓库。
 *
 * 职责边界：
 * - 这里持有全部可变的业务状态，并负责持久化（草稿 / 已保存 / 历史）。
 * - 组件只读 store、只调这里导出的 action；不直接写数组，不直接访问宿主。
 * - 需要用户输入的流程（保存命名、删除确认）由组件用模态框收集，再把结果回传给这里的
 *   action。状态层不弹窗，保证可以在测试里直接调用。
 *
 * 所有写路径集中在 update() 中，避免状态散落导致后续维护时找不到真正的来源。
 */

function createInitialState() {
  return {
    /** 宿主是否可用。false 时工作台只显示降级提示。 */
    ready: false,
    storageAvailable: true,
    protocol: "http",
    activeSavedId: null,
    activeName: "",
    activeFolder: "",
    http: defaultHttp(),
    grpc: defaultGrpc(),
    ws: defaultWs(),
    /** 新建请求使用的默认超时；单个请求可在「选项」里覆盖。 */
    settings: defaultSettings(),
    /**
     * 全局变量与多个环境。
     *
     * 单独持久化在 `variables` 键里，不写进每个请求快照：切换环境不该改动草稿，
     * 也不该把 secret 值复制进历史记录。
     */
    variables: defaultVariables(),
    /**
     * 集合导入预览：collection/parse 的产物加源文件名；null 表示没有待确认的导入。
     * 预览阶段不写任何存储，用户确认后才一次性落库。
     */
    importPreview: null,
    /** 导入 / 导出进行中：按钮据此禁用，避免重复提交。 */
    importing: false,
    exporting: false,
    savedIndex: [],
    folderIndex: [],
    historyIndex: [],
    response: null,
    responseTab: "body",
    sending: false,
    discovering: false,
    /** 已发出终止指令，等 sidecar 收尾。 */
    canceling: false,
    /**
     * 流式保存的进行期状态；null 表示没有在下载。
     * `totalBytes` 未知（chunked / 压缩后）时为 -1，`fileName` 在 start 返回前先用 URL 推断值。
     */
    download: null,
    /** 交互式会话（客户端流 / 双向流）的运行期状态；不持久化，见 createStreamState。 */
    stream: createStreamState(),
    /**
     * 发送前校验失败的原因（目前只有 JSON 正文）；null 表示没有拦下来的问题。
     * 属于运行期状态，不进草稿/历史，编辑正文或切换请求时清空。
     */
    bodyIssue: null,
  };
}

// 交互式会话的运行期状态在 lib/stream.js 里（gRPC 与 SSE 共用）：
// 它和协议配置分开，时间线无法重放，不该跟着请求一起保存。
export const state = writable(createInitialState());

/** 折叠的目录路径集合。仅影响展示，不持久化。 */
export const collapsedFolders = writable(new Set());

/** 已保存接口列表的搜索词。仅影响侧栏展示，不持久化。 */
export const savedQuery = writable("");

/** 更新搜索词；清空时传空串。 */
export function setSavedQuery(value) {
  savedQuery.set(String(value ?? ""));
}

/** 轻提示。null 表示不显示。 */
export const toast = writable(null);

/**
 * 界面布局偏好：请求 / 响应分栏比例、历史分组是否折叠、历史面板占多高。
 *
 * 单独存在 "layout" 键里，不写进请求快照：同一台机器上所有请求共用同一个偏好，
 * 也不会因为切换请求被草稿覆盖。
 */
export const layout = writable({ split: 0.5, historyCollapsed: false, historyRatio: null });

let storage = null;
let draftTimer = null;
let toastTimer = null;
let splitTimer = null;
let t = translator();

/**
 * 当前这次请求。
 *
 * sidecar 的取消是按 requestId 定位的，所以「正在跑的是谁」必须和状态分开记。
 * seq 用来丢弃被终止、或被新请求取代之后才回来的结果。
 */
let activeRun = null;
let runSeq = 0;
let cancelTimer = null;
const CANCEL_RPC_TIMEOUT_MS = 5000;
/** 终止指令发出后最多再等这么久；后端没有收尾也要让界面先退出加载态。 */
const CANCEL_SETTLE_MS = 8000;

/**
 * 当前这次流式保存。
 *
 * 下载不复用 activeRun：它没有 requestId，取消也走另一条 RPC（http/download/cancel），
 * 而且和 send 共享不了"迟到结果"的判断。seq 用来丢弃被取消/被新请求取代之后才回来的读取。
 */
let activeDownload = null;
let downloadSeq = 0;

/** 语言切换后刷新状态层使用的翻译函数。 */
export function refreshTranslator() {
  t = translator();
}

function update(fn) {
  state.update((currentState) => {
    const next = fn(currentState);
    return next === undefined ? currentState : next;
  });
}

/** 同步读取当前状态。 */
export function current() {
  return get(state);
}

/** 分栏比例的合法区间。太窄的一侧连工具栏都放不下，所以留 25% 下界。 */
export function clampSplit(value) {
  const parsed = Number(value);
  if (!Number.isFinite(parsed)) return 0.5;
  return Math.max(0.25, Math.min(0.75, parsed));
}

/** 把当前布局偏好整体写回同一个 "layout" 键。 */
function persistLayout() {
  if (storage) void storage.set("layout", get(layout));
}

/** 更新分栏比例并持久化（拖拽时高频调用，写存储做防抖）。 */
export function setSplit(value) {
  const split = clampSplit(value);
  layout.update((current) => (Math.abs(current.split - split) < 0.001 ? current : { ...current, split }));
  clearTimeout(splitTimer);
  splitTimer = setTimeout(persistLayout, 400);
}

/**
 * 折叠 / 展开历史分组。
 *
 * 历史最多 30 条，展开时会把侧栏剩余高度吃满，已保存的接口目录只剩几行可见；
 * 折叠后这段高度让给目录树。折叠状态和分栏比例存在同一个 layout 键里，下次打开保持一致。
 */
export function toggleHistory() {
  layout.update((current) => ({ ...current, historyCollapsed: !current.historyCollapsed }));
  clearTimeout(splitTimer);
  persistLayout();
}

/** 历史面板占比的合法区间：太小时一条记录都露不全，太大时目录树会被挤没。 */
export const HISTORY_RATIO_MIN = 0.12;
export const HISTORY_RATIO_MAX = 0.8;
/** 没设置过时的占比：与历史列表自动占高的上限一致。 */
const HISTORY_RATIO_DEFAULT = 0.35;

export function clampHistoryRatio(value) {
  const parsed = Number(value);
  if (!Number.isFinite(parsed)) return HISTORY_RATIO_DEFAULT;
  return Math.max(HISTORY_RATIO_MIN, Math.min(HISTORY_RATIO_MAX, parsed));
}

/**
 * 设置历史面板占「已保存 + 历史两块列表可用高度」的比例。
 *
 * 比例而不是像素：侧栏高度变化时两块列表按同一比例缩放。没设置过时历史按内容占高，
 * 第一次拖动分隔条后固定下来。
 */
export function setHistoryRatio(value) {
  const historyRatio = clampHistoryRatio(value);
  layout.update((current) => (current.historyRatio === historyRatio ? current : { ...current, historyRatio }));
  // 拖拽时高频调用，和分栏比例共用同一个防抖计时器，反正写的都是整份 layout。
  clearTimeout(splitTimer);
  splitTimer = setTimeout(persistLayout, 400);
}

/** 更新默认超时设置并持久化。 */
export function updateSettings(patch) {
  const previous = current().settings;
  const settings = normalizeSettings({ ...previous, ...patch });
  update((s) => ({
    ...s,
    settings,
    // 当前请求如果还在用旧默认值（没有单独改过），跟着新默认一起走；
    // 已经手动覆盖过的请求保持原值，避免"改全局设置把单个请求也改了"。
    http: s.http.timeoutMs === previous.httpTimeoutMs ? { ...s.http, timeoutMs: settings.httpTimeoutMs } : s.http,
    grpc: s.grpc.timeoutMs === previous.grpcTimeoutMs ? { ...s.grpc, timeoutMs: settings.grpcTimeoutMs } : s.grpc,
  }));
  if (storage) void storage.set("settings", settings);
  scheduleDraftPersist();
  return settings;
}

export function showToast(message, tone, durationMs = 3200) {
  if (!message) return;
  toast.set({ message, tone: tone || "" });
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => toast.set(null), durationMs);
}

export function dismissToast() {
  clearTimeout(toastTimer);
  toast.set(null);
}

// ---------------------------------------------------------------------------
// 持久化
// ---------------------------------------------------------------------------

const savedKey = (id) => `saved.entry.${id}`;
const historyKey = (id) => `history.entry.${id}`;

async function readIndex(key) {
  const value = await storage.get(key);
  return Array.isArray(value) ? value.filter((item) => item && typeof item.id === "string") : [];
}

async function readFolders(key) {
  const value = await storage.get(key);
  return Array.isArray(value) ? value.map(normalizeFolder).filter(Boolean) : [];
}

let draftTooLargeWarned = false;

export function scheduleDraftPersist() {
  clearTimeout(draftTimer);
  draftTimer = setTimeout(async () => {
    const payload = toSnapshot(current());
    try {
      if (byteLength(JSON.stringify(payload)) > DRAFT_LIMIT) {
        // 草稿是自动保存的，失败不能静默：否则用户以为下次还能恢复。
        if (!draftTooLargeWarned) {
          draftTooLargeWarned = true;
          showToast(t("draftTooLarge"), "warn");
        }
        return;
      }
    } catch {
      return;
    }
    await storage.set("draft", payload);
  }, 450);
}

let storageErrorAt = 0;

async function persistSavedIndex(index) {
  await storage.set("saved.index", index);
}

async function persistFolders(folders) {
  await storage.set("folder.index", folders);
}

function ensureFolderPath(folders, folder) {
  const value = normalizeFolder(folder);
  if (!value) return folders;
  const known = new Set(folders.map(normalizeFolder));
  const next = [...folders];
  for (const path of folderAncestors(value)) {
    if (known.has(path)) continue;
    next.push(path);
    known.add(path);
  }
  return next.sort((a, b) => a.localeCompare(b));
}

function expandFolder(folder) {
  const target = normalizeFolder(folder);
  if (!target) return;
  collapsedFolders.update((set) => {
    if (!set.has(target)) return set;
    const next = new Set(set);
    next.delete(target);
    return next;
  });
}

export function toggleFolder(folder) {
  collapsedFolders.update((set) => {
    const next = new Set(set);
    if (next.has(folder)) next.delete(folder);
    else next.add(folder);
    return next;
  });
}

/** 目录列表：已登记目录与请求实际所在目录的并集。 */
export function listFolders() {
  const s = current();
  return collectFolders(s.folderIndex, s.savedIndex);
}

// ---------------------------------------------------------------------------
// 变量与环境
// ---------------------------------------------------------------------------
//
// 变量的唯一来源是 state.variables，持久化在独立的 `variables` 键里：
// - 切环境不改草稿，草稿 / 历史 / 快照里始终是 `{{name}}` 原文；
// - secret 值只在这里和展开后的请求参数里出现，不进历史、不进导出（默认）。

/**
 * 变量写入状态。
 *
 * lastPersisted 是"存储里确实有"的那一份：写入失败时用它回滚内存态，避免出现
 * 「界面有、重载后没有」。计时器负责去抖——逐字符编辑时每个按键都写整份变量
 * 既慢，又会在接近上限时连续触发失败提示。
 */
let variablesTimer = null;
let variablesPending = null;
let variablesWriting = false;
let lastPersistedVariables = null;
let variablesErrorAt = 0;

const VARIABLES_DEBOUNCE_MS = 250;
const VARIABLES_ERROR_TOAST_MS = 3000;

function variablesBudgetToast(issue) {
  showToast(t("variablesTooLarge", { size: formatBytes(issue.size), limit: formatBytes(issue.limit) }), "error");
}

function variablesWriteFailedToast() {
  const now = Date.now();
  if (now - variablesErrorAt < VARIABLES_ERROR_TOAST_MS) return;
  variablesErrorAt = now;
  showToast(t("variablesSaveFailed"), "error");
}

/** 立刻写一次变量集；失败时回滚内存态并把原因说清楚。 */
async function flushVariables() {
  if (variablesWriting || !variablesPending) return;
  const payload = variablesPending;
  variablesPending = null;
  variablesWriting = true;
  try {
    const stored = await storage.set("variables", payload);
    if (stored) {
      lastPersistedVariables = payload;
      return;
    }
    const fallback = lastPersistedVariables || defaultVariables();
    update((s) => ({ ...s, variables: fallback }));
    variablesWriteFailedToast();
  } finally {
    variablesWriting = false;
  }
  // 写入期间又有新编辑：接着写最新的一份。
  if (variablesPending) void flushVariables();
}

function scheduleVariablesPersist(variables) {
  variablesPending = variables;
  clearTimeout(variablesTimer);
  variablesTimer = setTimeout(() => {
    variablesTimer = null;
    void flushVariables();
  }, VARIABLES_DEBOUNCE_MS);
}

/**
 * 变量写入的唯一入口：先归一化、再按预算拦截，最后落盘。
 *
 * keepBlank 必须打开：编辑期刚新增的空白行也是合法状态，归一化若把它们丢掉，
 * 「新增变量」按钮就会看起来没反应。
 *
 * 超出单值预算时**不更新内存态**：把界面状态改成写不进去的样子，等于制造
 * 「显示已保存、重载后消失」。调用方拿到的仍是当前（未超预算的）变量集。
 */
function patchVariables(next) {
  const variables = normalizeVariables(next, { keepBlank: true });
  const issue = variablesBudgetIssue(variables);
  if (issue) {
    variablesBudgetToast(issue);
    return current().variables;
  }
  update((s) => ({ ...s, variables }));
  scheduleVariablesPersist(variables);
  return variables;
}

/** 取某个作用域的变量行；scope 为 "global" 或环境 id。 */
function scopeRows(variables, scope) {
  if (scope === "global") return variables.globals;
  return variables.environments.find((env) => env.id === scope)?.variables || [];
}

/** 生成新的变量集：只改指定作用域的行，其他环境原样保留。 */
function withScopeRows(variables, scope, fn) {
  if (scope === "global") return { ...variables, globals: fn(variables.globals) };
  return {
    ...variables,
    environments: variables.environments.map((env) =>
      env.id === scope ? { ...env, variables: fn(env.variables) } : env,
    ),
  };
}

export function setActiveEnvironment(id) {
  const variables = current().variables;
  const next = String(id || "");
  if (next && !variables.environments.some((env) => env.id === next)) return false;
  if (variables.activeEnvironmentId === next) return true;
  patchVariables({ ...variables, activeEnvironmentId: next });
  return true;
}

/** 新增环境；返回新环境的 id，方便调用方紧接着选中它。 */
export function addEnvironment(name) {
  const variables = current().variables;
  const label = String(name || "").trim() || t("newEnvironmentName", { index: variables.environments.length + 1 });
  const id = uid();
  patchVariables({ ...variables, environments: [...variables.environments, { id, name: label, variables: [] }] });
  return id;
}

export function renameEnvironment(id, name) {
  const variables = current().variables;
  const label = String(name || "").trim();
  if (!label) return false;
  if (!variables.environments.some((env) => env.id === id)) return false;
  patchVariables({
    ...variables,
    environments: variables.environments.map((env) => (env.id === id ? { ...env, name: label } : env)),
  });
  return true;
}

/** 复制环境：变量行一起复制，secret 标记保留，避免复制后掩码状态变样。 */
export function duplicateEnvironment(id) {
  const variables = current().variables;
  const source = variables.environments.find((env) => env.id === id);
  if (!source) return "";
  const copy = {
    id: uid(),
    name: uniqueEnvironmentName(`${source.name} ${t("copySuffix")}`, variables.environments),
    variables: source.variables.map((row) => ({ ...row })),
  };
  patchVariables({ ...variables, environments: [...variables.environments, copy] });
  return copy.id;
}

export function deleteEnvironment(id) {
  const variables = current().variables;
  if (!variables.environments.some((env) => env.id === id)) return false;
  patchVariables({
    ...variables,
    environments: variables.environments.filter((env) => env.id !== id),
    activeEnvironmentId: variables.activeEnvironmentId === id ? "" : variables.activeEnvironmentId,
  });
  return true;
}

/** 追加一行空变量；条数到顶时拒绝并说明，而不是悄悄不生效。 */
export function addVariable(scope) {
  const variables = current().variables;
  const rows = scopeRows(variables, scope);
  if (rows.filter((row) => String(row.name || "").trim()).length >= VARIABLE_COUNT_LIMIT) {
    showToast(t("variableCountLimit", { limit: VARIABLE_COUNT_LIMIT }), "error");
    return false;
  }
  patchVariables(withScopeRows(variables, scope, (list) => [...list, blankVariable()]));
  return true;
}

/**
 * 改一行变量。值超过单值上限时拒绝整次修改：
 * 宿主存储是整库共享的，一条超长变量会把别的请求挤出配额。
 */
export function patchVariable(scope, index, patch) {
  const variables = current().variables;
  const row = scopeRows(variables, scope)[index];
  if (!row || !patch || typeof patch !== "object") return false;
  if (typeof patch.value === "string" && byteLength(patch.value) > VARIABLE_VALUE_LIMIT) {
    showToast(
      t("variableValueLimit", {
        name: String(row.name || "").trim() || t("variable"),
        size: formatBytes(VARIABLE_VALUE_LIMIT),
      }),
      "error",
    );
    return false;
  }
  patchVariables(
    withScopeRows(variables, scope, (list) =>
      list.map((item, itemIndex) => (itemIndex === index ? { ...item, ...patch } : item)),
    ),
  );
  return true;
}

export function removeVariable(scope, index) {
  const variables = current().variables;
  if (index < 0 || index >= scopeRows(variables, scope).length) return false;
  patchVariables(withScopeRows(variables, scope, (list) => list.filter((_, itemIndex) => itemIndex !== index)));
  return true;
}

/** 同名环境追加序号，避免导入两份 Postman 环境后分不清哪份是哪份。 */
function uniqueEnvironmentName(base, environments) {
  const wanted = String(base || "").trim() || "Environment";
  const taken = new Set(environments.map((env) => env.name));
  if (!taken.has(wanted)) return wanted;
  for (let index = 2; ; index += 1) {
    const candidate = `${wanted} (${index})`;
    if (!taken.has(candidate)) return candidate;
  }
}

/**
 * 导入 Postman Environment JSON（已解析成对象）。
 *
 * 新环境从不覆盖已有环境：同名时加序号，导入动作可以放心重复执行。
 * 返回新环境 id；导入失败返回空串（提示已弹）。
 */
export function importVariablesEnvironment(value) {
  const parsed = parsePostmanEnvironment(value);
  if (!parsed) {
    showToast(t("environmentImportInvalid"), "error");
    return "";
  }
  const issue = variableRowsIssue(parsed.variables);
  if (issue) {
    showToast(
      issue.reason === "count"
        ? t("variableCountLimit", { limit: VARIABLE_COUNT_LIMIT })
        : t("variableValueLimit", { name: issue.name || t("variable"), size: formatBytes(VARIABLE_VALUE_LIMIT) }),
      "error",
    );
    return "";
  }
  const variables = current().variables;
  const id = uid();
  const name = uniqueEnvironmentName(parsed.name || t("importedEnvironment"), variables.environments);
  patchVariables({
    ...variables,
    environments: [...variables.environments, { id, name, variables: parsed.variables }],
    activeEnvironmentId: id,
  });
  showToast(t("environmentImported", { name, count: parsed.variables.length }), "ok");
  return id;
}

/**
 * 导入 `.env` 文本（README 承诺过、但实现里只有导出）。
 *
 * 与环境导入共用同一套"新环境不覆盖、同名加序号"的规则；空文件或没有一条合法
 * KEY=VALUE 时给出可操作的提示，而不是建一个空环境。
 */
export function importEnvText(text, fileName = "") {
  const rows = parseEnvFile(text);
  if (!rows.length) {
    showToast(t("envImportInvalid"), "error");
    return "";
  }
  const issue = variableRowsIssue(rows);
  if (issue) {
    showToast(
      issue.reason === "count"
        ? t("variableCountLimit", { limit: VARIABLE_COUNT_LIMIT })
        : t("variableValueLimit", { name: issue.name || t("variable"), size: formatBytes(VARIABLE_VALUE_LIMIT) }),
      "error",
    );
    return "";
  }
  const variables = current().variables;
  const id = uid();
  // 文件名去掉扩展名就是最自然的环境名；没有文件名时用通用兜底。
  const base = String(fileName || "").replace(/\.[^.]+$/, "").trim() || t("importedEnvironment");
  const name = uniqueEnvironmentName(base, variables.environments);
  patchVariables({
    ...variables,
    environments: [...variables.environments, { id, name, variables: rows }],
    activeEnvironmentId: id,
  });
  showToast(t("environmentImported", { name, count: rows.length }), "ok");
  return id;
}

/**
 * 导出某个作用域（"global" 或环境 id）的变量。
 *
 * format 为 `postman` 或 `dotenv`；secret 默认跳过，只有显式勾选才写出明文。
 */
export async function exportVariablesEnvironment(scope, format = "postman", options = {}) {
  const variables = current().variables;
  const env = scope === "global" ? null : variables.environments.find((item) => item.id === scope);
  const rows = env ? env.variables : variables.globals;
  const name = env ? env.name : t("globals");
  if (!rows.some((row) => String(row.name || "").trim())) {
    showToast(t("environmentEmpty"), "warn");
    return false;
  }
  const text =
    format === "dotenv"
      ? envFileText(name, rows, options)
      : `${JSON.stringify(postmanEnvironmentJson(name, rows, options), null, 2)}\n`;
  const extension = format === "dotenv" ? "env" : "postman_environment.json";
  const fileName = `${safeFileName(name, "environment")}.${extension}`;
  const delivery = await saveOrCopyText(
    fileName,
    text,
    format === "dotenv" ? "text/plain; charset=utf-8" : "application/json",
  );
  if (delivery === "saved") showToast(t("fileSaved", { name: fileName }), "ok");
  else if (delivery === "copied") showToast(t("copiedToClipboard"), "ok");
  else if (delivery === "failed") showToast(t("fileSaveFailed", { name: fileName }), "error");
  return delivery === "saved" || delivery === "copied";
}

/**
 * 把一段文本落盘；宿主不支持保存时退回剪贴板。
 *
 * 只负责"投递"并返回结果，文案由调用方决定：一次导出成功之后往往还要补一句
 * "导出了多少条"，如果这里先弹一次、调用方再弹一次，前一条会被覆盖掉。
 *
 * @returns {Promise<"saved" | "copied" | "canceled" | "failed">}
 */
async function saveOrCopyText(fileName, text, contentType) {
  if (!host.available) return "failed";
  const result = await host.saveTextFile(fileName, text, { contentType });
  if (result === "saved" || result === "canceled") return result;
  // 宿主没有保存能力（或保存失败）时，先在浏览器里直接下载成文件：
  // 导出本来就是"给我一个文件"，剪贴板只是最后一层兜底。
  if (host.downloadTextFile(fileName, text, contentType)) return "saved";
  try {
    await host.copy(text);
    return "copied";
  } catch {
    return "failed";
  }
}

// ---------------------------------------------------------------------------
// 初始化
// ---------------------------------------------------------------------------

export async function initialize() {
  if (!host.available) {
    update((s) => ({ ...s, ready: false }));
    return;
  }

  await host.ready();
  t = translator();

  storage = host.createStorage({
    onDegraded: () => update((s) => ({ ...s, storageAvailable: false })),
    // 变量写入有自己的回滚与提示（见 flushVariables），这里只处理其它键。
    // 每次失败都要能看见：只提示第一次会让后续失败又变成静默丢数据。
    onWriteFailed: (key) => {
      if (key === "variables") return;
      const now = Date.now();
      if (now - storageErrorAt < VARIABLES_ERROR_TOAST_MS) return;
      storageErrorAt = now;
      showToast(t("storageUnavailable"), "warn");
    },
  });

  const [savedIndex, folderIndex, historyIndex, storedSettings, storedVariables, draft] = await Promise.all([
    readIndex("saved.index"),
    readFolders("folder.index"),
    readIndex("history.index"),
    storage.get("settings"),
    storage.get("variables"),
    storage.get("draft"),
  ]);

  const settings = normalizeSettings(storedSettings);
  // 记住"存储里确实有的那一份"，变量写入失败时用它回滚。
  lastPersistedVariables = normalizeVariables(storedVariables);
  update((s) => ({
    ...s,
    ready: true,
    savedIndex,
    folderIndex,
    historyIndex,
    settings,
    // 旧版本没有这个键：归一化后是空集合，界面显示"没有变量"而不是报错。
    variables: normalizeVariables(storedVariables),
    // 没有草稿时，空表单的超时也应该跟着用户设置的默认值走。
    ...(draft && typeof draft === "object"
      ? {}
      : {
          http: { ...s.http, timeoutMs: settings.httpTimeoutMs },
          grpc: { ...s.grpc, timeoutMs: settings.grpcTimeoutMs },
        }),
  }));

  const storedLayout = await storage.get("layout");
  if (storedLayout && typeof storedLayout === "object") {
    const stored = /** @type {{ split?: unknown, historyCollapsed?: unknown, historyRatio?: unknown }} */ (storedLayout);
    const split = Number(stored.split);
    const ratio = stored.historyRatio;
    layout.set({
      split: Number.isFinite(split) ? clampSplit(split) : 0.5,
      historyCollapsed: Boolean(stored.historyCollapsed),
      historyRatio: ratio === null || ratio === undefined ? null : clampHistoryRatio(ratio),
    });
  }

  if (draft && typeof draft === "object") applySnapshotToState(draft);
}

/** 把一份快照写入表单状态。 */
export function applySnapshotToState(snapshot) {
  abortFormUploads(current().http.formRows);
  const normalized = applySnapshot(snapshot, current().settings);
  // 旧会话属于上一个请求；不关就会在 sidecar 里留着一条没人用的流。
  resetStreamSession("", false);
  update((s) => ({
    ...s,
    protocol: normalized.protocol,
    http: normalized.http,
    grpc: normalized.grpc,
    ws: normalized.ws,
    responseTab: normalized.responseTab,
    bodyIssue: null,
    // 切换请求时清掉上一次的发现结果，避免把 A 服务的 method 用到 B 服务上。
    response: null,
  }));
  // services / methods 属于运行期字段，不持久化；打开已保存请求或恢复草稿后
  // 需要重新拉一次，否则客户端流的多消息编辑器会因为不知道方法类型而消失。
  void hydrateGrpcMethods();
}

/**
 * 请求身份指纹：用来丢弃"请求已经切走之后才回来的"方法列表。
 *
 * 只包含决定方法描述符的字段；messages/metadata 变化不影响，避免用户输入时反复加载。
 */
function grpcIdentity(s) {
  const grpc = s.grpc;
  const files = grpc.protoFiles.map((file) => `${file.name}:${file.content.length}`).join(",");
  return [s.protocol, grpc.schemaMode, grpc.target.trim(), grpc.service, files].join("|");
}

/**
 * 打开请求后补齐 gRPC 方法信息。
 *
 * 静默执行：目标连不上时不要弹错误打断"只是打开一个历史记录"，用户会在真正点调用时
 * 看到具体失败原因。按请求身份记录进行中的加载，切到别的请求不会把它的加载吞掉。
 */
const hydratingGrpcIdentities = new Set();
async function hydrateGrpcMethods() {
  const s = current();
  if (s.protocol !== "grpc" || !s.grpc.service || s.grpc.methods.length || !host.available) return;
  if (s.grpc.schemaMode === "file" ? !s.grpc.protoFiles.length : !s.grpc.target.trim()) return;
  const identity = grpcIdentity(s);
  if (hydratingGrpcIdentities.has(identity)) return;
  hydratingGrpcIdentities.add(identity);
  try {
    await loadGrpcMethods({ silent: true });
  } finally {
    hydratingGrpcIdentities.delete(identity);
  }
}

// ---------------------------------------------------------------------------
// 表单编辑
// ---------------------------------------------------------------------------

export function setProtocol(protocol) {
  if (protocol !== "http" && protocol !== "grpc" && protocol !== "ws") return;
  if (current().protocol !== protocol) resetStreamSession("", false);
  update((s) => ({
    ...s,
    protocol,
    // 响应属于刚才那个请求；切到另一种协议后继续显示旧响应会让人以为它是新请求的结果。
    ...(s.protocol === protocol ? {} : { response: null, responseTab: "body" }),
  }));
  scheduleDraftPersist();
  if (protocol === "grpc") void hydrateGrpcMethods();
}

export function patchHttp(patch) {
  update((s) => ({
    ...s,
    // 正文、类型或方法一变，上一次的 JSON 校验结论就过期了，不能留着旧的错误条。
    bodyIssue: "bodyText" in patch || "bodyType" in patch || "method" in patch ? null : s.bodyIssue,
    http: { ...s.http, ...patch },
  }));
  scheduleDraftPersist();
}

export function patchWs(patch) {
  update((s) => ({ ...s, ws: { ...s.ws, ...patch } }));
  scheduleDraftPersist();
}

/** 关掉发送前校验的错误条。 */
export function clearBodyIssue() {
  update((s) => (s.bodyIssue ? { ...s, bodyIssue: null } : s));
}

// --- Form / Multipart Form 编辑 -------------------------------------------

/** 用最新状态更新表单行，避免事件闭包里的旧数组覆盖用户刚输入的内容。 */
export function updateFormRows(updater) {
  update((s) => ({ ...s, http: { ...s.http, formRows: updater(s.http.formRows || []) } }));
  scheduleDraftPersist();
}

export function addFormRow(kind = "text") {
  updateFormRows((rows) => [...rows, blankFormRow(kind)]);
}

export function patchFormRow(index, patch) {
  updateFormRows((rows) => rows.map((row, rowIndex) => (rowIndex === index ? { ...row, ...patch } : row)));
}

/** 文本 ⇄ 文件切换；切回文本时释放已经暂存的文件，避免占着磁盘没人用。 */
export function setFormRowKind(index, kind) {
  const row = (current().http.formRows || [])[index];
  if (!row || row.kind === kind || (kind !== "text" && kind !== "file")) return;
  if (kind === "text") {
    for (const file of row.files || []) void abortStagedUpload(file.uploadId);
    updateFormRows((rows) => rows.map((item, rowIndex) => (rowIndex === index ? { ...item, kind, files: [] } : item)));
    return;
  }
  updateFormRows((rows) => rows.map((item, rowIndex) => (rowIndex === index ? { ...item, kind } : item)));
}

export function removeFormRow(index) {
  const row = (current().http.formRows || [])[index];
  for (const file of row?.files || []) void abortStagedUpload(file.uploadId);
  updateFormRows((rows) => rows.filter((_, rowIndex) => rowIndex !== index));
}

export function removeFormFile(fileId) {
  const target = findFormFile(current().http.formRows, fileId);
  if (target?.file?.uploadId) void abortStagedUpload(target.file.uploadId);
  updateFormRows((rows) =>
    rows.map((row) => (row.kind === "file" ? { ...row, files: (row.files || []).filter((file) => file.id !== fileId) } : row)),
  );
}

/** 在最新的行状态里按 id 找文件（包括被禁用 / 已删除但仍在暂存中的行）。 */
function findFormFile(rows, fileId) {
  for (const row of Array.isArray(rows) ? rows : []) {
    if (row?.kind !== "file") continue;
    const file = (row.files || []).find((item) => item.id === fileId);
    if (file) return { row, file };
  }
  return null;
}

function patchFormFile(fileId, patch) {
  updateFormRows((rows) =>
    rows.map((row) => {
      if (row.kind !== "file") return row;
      let changed = false;
      const files = (row.files || []).map((file) => {
        if (file.id !== fileId) return file;
        changed = true;
        return { ...file, ...patch };
      });
      return changed ? { ...row, files } : row;
    }),
  );
}

/** 删除 sidecar 里的暂存文件。失败不影响界面，过期后由后端自行回收。 */
async function abortStagedUpload(uploadId) {
  if (!uploadId || !host.available) return;
  try {
    await host.invoke("http/upload/abort", { uploadId }, { timeoutMs: 5000 });
  } catch {
    // 暂存文件有 TTL；这里失败不需要打断用户。
  }
}

function abortFormUploads(rows) {
  for (const row of Array.isArray(rows) ? rows : []) {
    for (const file of row?.files || []) void abortStagedUpload(file.uploadId);
  }
}

/**
 * sidecar 重启或暂存区回收后，内存里的 uploadId 会全部失效。
 * 保留文件名与大小，只把 uploadId 清掉，让发送前的检查给出「重新选择」而不是
 * 把 sidecar 的 Upload has expired 直接甩给用户。
 */
function invalidateFormUploads() {
  updateFormRows((rows) =>
    rows.map((row) => ({
      ...row,
      files: (row.files || []).map((file) =>
        file.uploadId ? { ...file, uploadId: "", status: "missing", progress: 0 } : file,
      ),
    })),
  );
}

/**
 * 给某一行添加文件（多选追加），或替换该行里的一个文件。
 *
 * 先按配额预检，再插占位行，然后逐个分块传给 sidecar。文件内容不经过 store 的
 * 快照状态，只保留 uploadId；切换请求或移除文件时释放。
 */
export async function addFormFiles(rowIndex, sources, options = {}) {
  const list = (Array.isArray(sources) ? sources : []).filter(Boolean);
  if (!list.length) return;
  const rows = current().http.formRows || [];
  const row = rows[rowIndex];
  if (!row) {
    for (const source of list) void source.close?.();
    return;
  }

  const { accepted, rejected } = planFormFiles(rows, list, { rowIndex, fileId: options.fileId });
  for (const item of rejected) void item.source?.close?.();
  if (rejected.length) showToast(describeRejectedFiles(rejected), "error", 5200);
  if (!accepted.length) return;

  if (options.fileId) {
    const replaced = findFormFile(rows, options.fileId)?.file;
    if (replaced?.uploadId) void abortStagedUpload(replaced.uploadId);
  }

  const placeholders = accepted.map((source) => ({
    id: uid(),
    fileName: source.fileName,
    contentType: source.contentType || guessContentType(source.fileName),
    size: Number(source.size) || 0,
    uploadId: "",
    status: "staging",
    progress: 0,
  }));

  updateFormRows((currentRows) =>
    currentRows.map((currentRow, index) => {
      if (index !== rowIndex) return currentRow;
      const files = (currentRow.files || []).filter((file) => !options.fileId || file.id !== options.fileId);
      return { ...currentRow, kind: "file", files: [...files, ...placeholders] };
    }),
  );

  // 串行暂存：文件本来就在本地磁盘上，并行只会让进度抖动。
  for (let index = 0; index < accepted.length; index += 1) {
    await stageUploadSource(placeholders[index], accepted[index]);
  }
}

/** 把拒绝原因写成一句能看懂的话：带上实际大小、上限和"未添加"。 */
function describeRejectedFiles(rejected) {
  const first = rejected[0];
  let message;
  if (first.reason === "size") {
    message = t("formFileTooLarge", {
      name: first.fileName,
      actual: formatBytes(first.size),
      limit: formatBytes(first.limit),
    });
  } else if (first.reason === "total") {
    message = t("formTotalTooLarge", {
      name: first.fileName,
      actual: formatBytes(first.size),
      total: formatBytes(first.total),
      limit: formatBytes(first.limit),
    });
  } else if (first.reason === "count") {
    message = t("formFileCountLimit", {
      name: first.fileName,
      current: first.current,
      limit: first.limit,
    });
  } else {
    message = t("formFileUnreadable", { name: first.fileName });
  }
  if (rejected.length === 1) return message;
  return `${message} ${t("formFilesRejectedMore", { count: rejected.length - 1 })}`;
}

/** 把一个上传源分块写进 sidecar 暂存文件，并同步进度。 */
async function stageUploadSource(file, source) {
  let uploadId = "";
  let lastPercent = -1;
  try {
    const begun = await host.invoke(
      "http/upload/begin",
      { fileName: file.fileName, size: Math.max(0, Number(source.size) || 0) },
      { timeoutMs: 15000 },
    );
    uploadId = String(begun?.uploadId || "");
    if (!uploadId) throw new Error("missing upload id");

    let offset = 0;
    for (;;) {
      const chunk = await source.readChunk(offset, MULTIPART_UPLOAD_CHUNK);
      const length = Math.max(0, Number(chunk.length) || 0);
      if (length > 0) {
        await host.invoke("http/upload/chunk", { uploadId, dataBase64: chunk.dataBase64 }, { timeoutMs: 15000 });
        offset += length;
        const percent = file.size > 0 ? Math.min(100, Math.round((offset / file.size) * 100)) : 100;
        if (percent !== lastPercent) {
          lastPercent = percent;
          patchFormFile(file.id, { progress: percent });
        }
      }
      if (chunk.eof) break;
      if (length <= 0) throw new Error("empty chunk");
    }

    // 暂存期间行可能被删除 / 切换请求，此时内容已经没人要了。
    if (!findFormFile(current().http.formRows, file.id)) {
      void abortStagedUpload(uploadId);
      return;
    }
    patchFormFile(file.id, { uploadId, size: offset || file.size, status: "ready", progress: 100 });
  } catch {
    if (uploadId) void abortStagedUpload(uploadId);
    if (findFormFile(current().http.formRows, file.id)) {
      patchFormFile(file.id, { status: "error", progress: 0 });
      showToast(t("formFileStageFailed", { name: file.fileName }), "error");
    }
  } finally {
    void source.close?.();
  }
}

/** 建流时定死的参数；改了就等同于"需要重连"，直接结束当前会话。 */
const SESSION_PARAM_KEYS = ["target", "tls", "skipTlsVerify", "metadata"];

function closeStreamForParamChange(patch) {
  if (!current().stream.id) return;
  if (!SESSION_PARAM_KEYS.some((key) => Object.prototype.hasOwnProperty.call(patch, key))) return;
  resetStreamSession(t("streamParamsChanged"));
}

/**
 * 描述符来源变了（服务 / 方法 / proto 文件）后回收旧会话。
 *
 * 这几种变化都会让当前会话「对不上」界面：它绑的是旧方法的 descriptor，继续留着只会在
 * sidecar 里占一条连接，直到空闲超时被回收。没有会话时什么都不做，避免凭空清掉时间线。
 */
function resetStreamForSchemaChange() {
  const stream = current().stream;
  if (!stream.id && stream.state !== "connecting") return;
  resetStreamSession("", false);
}

export function patchGrpc(patch) {
  closeStreamForParamChange(patch);
  update((s) => ({ ...s, grpc: { ...s.grpc, ...patch } }));
  scheduleDraftPersist();
}

/** 更新某个键值列表中的一行。用不可变更新，让 Svelte 准确感知变化。 */
export function patchKV(scope, listName, index, patch) {
  if (scope === "grpc" && listName === "metadata") closeStreamForParamChange({ metadata: true });
  update((s) => {
    const rows = s[scope][listName].map((row, i) => (i === index ? { ...row, ...patch } : row));
    return { ...s, [scope]: { ...s[scope], [listName]: rows } };
  });
  scheduleDraftPersist();
}

export function addKV(scope, listName) {
  update((s) => ({
    ...s,
    [scope]: { ...s[scope], [listName]: [...s[scope][listName], blankKV()] },
  }));
  scheduleDraftPersist();
}

export function removeKV(scope, listName, index) {
  update((s) => {
    const rows = s[scope][listName].filter((_, i) => i !== index);
    return { ...s, [scope]: { ...s[scope], [listName]: rows.length ? rows : [blankKV()] } };
  });
  scheduleDraftPersist();
}

export function setResponseTab(tab) {
  const next = tab === "headers" || tab === "request" ? tab : "body";
  update((s) => ({ ...s, responseTab: next }));
  scheduleDraftPersist();
}

export function setGrpcMethods(methods) {
  const previous = current().grpc.method;
  // 旧方法不在新列表里时会被顶成第一个：这是隐式换方法，同样得回收旧会话。
  const next = methods.some((method) => method.name === previous) ? previous : methods[0]?.name || "";
  if (next !== previous) resetStreamForSchemaChange();
  update((s) => ({ ...s, grpc: { ...s.grpc, methods, method: next } }));
}

export function setGrpcService(service) {
  if (service === current().grpc.service) return;
  resetStreamSession("", false);
  // 服务变了，输入消息的 schema 也随之变化：旧响应和旧请求体都不再成立。
  update((s) => ({
    ...s,
    grpc: { ...s.grpc, service, method: "", methods: [], messages: [""] },
    response: null,
  }));
  scheduleDraftPersist();
}

export function setGrpcMethod(method) {
  if (method === current().grpc.method) return;
  resetStreamSession("", false);
  // 方法变了：输入类型可能完全不同，旧请求体不能继续留着，旧响应也不再对应当前方法。
  update((s) => ({ ...s, grpc: { ...s.grpc, method, messages: [""] }, response: null }));
  scheduleDraftPersist();
}

/**
 * 切换 gRPC 方法描述来源。
 *
 * 两种来源的 service / method 不通用，切换时清空发现结果；导入 proto 后自动重新解析
 * 一次，省掉用户再点一次「发现服务」。
 */
export function setGrpcSchemaMode(mode) {
  if (mode !== "file" && mode !== "reflection") return;
  if (current().grpc.schemaMode === mode) return;
  resetStreamSession("", false);
  update((s) => ({
    ...s,
    grpc: { ...s.grpc, schemaMode: mode, services: [], service: "", methods: [], method: "", messages: [""] },
    response: null,
  }));
  scheduleDraftPersist();
  if (mode === "file" && current().grpc.protoFiles.length) void discoverGrpc();
}

/**
 * 导入或替换 proto 文件。
 *
 * 文件内容由调用方（组件）通过浏览器 File API 读好，这里只做归一化、限额与状态写入，
 * 这样 store 仍然不碰 DOM，测试里可以直接传对象。
 *
 * @param {{ name: string, content: string }[]} entries
 * @returns {{ added: number, rejected: { name: string, reason: "size" | "total" | "count" | "empty" | "duplicate" }[] }}
 */
export function addGrpcProtoFiles(entries) {
  const incoming = Array.isArray(entries) ? entries : [];
  /** @type {{ name: string, reason: "size" | "total" | "count" | "empty" | "duplicate" }[]} */
  const rejected = [];
  const accepted = [];
  const existing = new Map(current().grpc.protoFiles.map((file) => [file.name, file]));
  let total = [...existing.values()].reduce((sum, file) => sum + byteLength(file.content), 0);
  const batch = new Map();

  for (const entry of incoming) {
    const rawName = String(entry?.name || "").trim().replace(/\\/g, "/");
    const name = rawName.slice(rawName.lastIndexOf("/") + 1);
    const content = typeof entry?.content === "string" ? entry.content : "";
    if (!name || !content.trim()) {
      rejected.push({ name: rawName || "?", reason: "empty" });
      continue;
    }
    if (batch.has(name)) {
      if (batch.get(name) === content) continue;
      // 同一次拖入/多选里出现两个同名文件：无法在内存里区分，显式拒绝而不是静默覆盖。
      rejected.push({ name, reason: "duplicate" });
      continue;
    }
    batch.set(name, content);
    const size = byteLength(content);
    if (size > PROTO_FILE_LIMIT) {
      rejected.push({ name, reason: "size" });
      continue;
    }
    const previous = existing.get(name);
    const nextTotal = total - (previous ? byteLength(previous.content) : 0) + size;
    if (nextTotal > PROTO_TOTAL_LIMIT) {
      rejected.push({ name, reason: "total" });
      continue;
    }
    if (!previous && existing.size >= PROTO_FILE_COUNT_LIMIT) {
      rejected.push({ name, reason: "count" });
      continue;
    }
    total = nextTotal;
    existing.set(name, { name, content });
    accepted.push(name);
  }

  if (accepted.length) {
    const switching = current().grpc.schemaMode !== "file";
    // 从反射切到文件模式会把 service / method 清掉，旧会话的描述符来源已经不同。
    if (switching) resetStreamForSchemaChange();
    update((s) => ({
      ...s,
      grpc: {
        ...s.grpc,
        schemaMode: "file",
        protoFiles: [...existing.values()],
        // 从反射切过来时旧服务的描述符来源不同，先清掉；文件模式的再次导入则保留选择。
        ...(switching ? { services: [], service: "", methods: [], method: "" } : {}),
      },
    }));
    scheduleDraftPersist();
  }
  return { added: accepted.length, rejected };
}

export function removeGrpcProtoFile(name) {
  const target = String(name || "");
  // 服务 / 方法会被清空，旧会话绑的是被删文件编译出来的 descriptor，必须一起回收。
  resetStreamForSchemaChange();
  update((s) => ({
    ...s,
    grpc: {
      ...s.grpc,
      protoFiles: s.grpc.protoFiles.filter((file) => file.name !== target),
      // 服务是这一批文件编译出来的，少一个文件就可能整批编译不过（比如被删的正被别人
      // import）：先清空再让调用方重新解析，免得下拉框停在已经不成立的列表上。
      services: [],
      service: "",
      methods: [],
      method: "",
    },
  }));
  scheduleDraftPersist();
}

/** 清空由描述来源派生的服务 / 方法选择，并让草稿记住这个选择。 */
function clearGrpcSchema() {
  update((s) => ({ ...s, grpc: { ...s.grpc, services: [], service: "", methods: [], method: "" } }));
  scheduleDraftPersist();
}

export function setGrpcMessage(index, value) {
  update((s) => ({
    ...s,
    grpc: { ...s.grpc, messages: s.grpc.messages.map((item, i) => (i === index ? value : item)) },
  }));
  scheduleDraftPersist();
}

export function addGrpcMessage() {
  update((s) => ({ ...s, grpc: { ...s.grpc, messages: [...s.grpc.messages, ""] } }));
  scheduleDraftPersist();
}

export function removeGrpcMessage(index) {
  update((s) => {
    const rows = s.grpc.messages.filter((_, i) => i !== index);
    return { ...s, grpc: { ...s.grpc, messages: rows.length ? rows : [""] } };
  });
  scheduleDraftPersist();
}

export function formatGrpcMessage(index) {
  const raw = current().grpc.messages[index];
  if (!raw || !raw.trim()) return;
  try {
    setGrpcMessage(index, JSON.stringify(JSON.parse(raw), null, 2));
  } catch {
    showToast(t("invalidJsonMessage", { index: index + 1 }), "error");
  }
}

// ---------------------------------------------------------------------------
// 新建 / 保存 / 打开 / 删除
// ---------------------------------------------------------------------------

export function newRequest(folder) {
  const target = normalizeFolder(folder);
  abortFormUploads(current().http.formRows);
  resetStreamSession("", false);
  update((s) => ({
    ...s,
    activeSavedId: null,
    activeName: "",
    activeFolder: target,
    http: defaultHttp(s.settings),
    grpc: defaultGrpc(s.settings),
    ws: defaultWs(s.settings),
    response: null,
    responseTab: "body",
  }));
  expandFolder(target);
  scheduleDraftPersist();
  if (target) showToast(t("newRequestInFolder", { folder: target }), "ok");
}

/**
 * 保存当前请求。
 * @param {{ name: string, folder?: string } | null} identity 保存归属；为 null 表示放弃保存。
 * @param {boolean} asNew 为 true 时总是创建新条目。
 */
export async function saveCurrent(identity, asNew) {
  if (!identity) return null;

  const s = current();
  const payload = toSnapshot(s);
  const name = identity.name;
  const folder = normalizeFolder(identity.folder);
  const id = asNew || !s.activeSavedId ? uid() : s.activeSavedId;

  const record = { ...payload, name, folder };
  if (byteLength(JSON.stringify(record)) > SAVE_LIMIT) {
    showToast(t("requestTooLarge"), "error");
    return null;
  }

  const stored = await storage.set(savedKey(id), record);
  if (!stored) {
    showToast(t("saveFailed"), "error");
    return null;
  }

  let folderIndex = s.folderIndex;
  if (folder) {
    folderIndex = ensureFolderPath(folderIndex, folder);
    await persistFolders(folderIndex);
  }

  const entry = {
    id,
    name,
    folder,
    protocol: payload.protocol,
    method: requestMethod(payload),
    summary: summarize(payload, t("untitled")),
    updatedAt: Date.now(),
  };
  const savedIndex = [...s.savedIndex];
  const existing = savedIndex.findIndex((item) => item.id === id);
  if (existing >= 0) savedIndex[existing] = { ...savedIndex[existing], ...entry };
  else savedIndex.unshift(entry);

  update((st) => ({ ...st, savedIndex, folderIndex, activeSavedId: id, activeName: name, activeFolder: folder }));
  await persistSavedIndex(savedIndex);
  expandFolder(folder);
  showToast(t("savedToast", { name }), "ok");
  scheduleDraftPersist();
  return { id, name };
}

export async function openSaved(id) {
  const payload = await storage.get(savedKey(id));
  if (!payload) {
    showToast(t("loadFailed"), "error");
    return;
  }
  const entry = current().savedIndex.find((item) => item.id === id);
  applySnapshotToState(payload);
  update((s) => ({
    ...s,
    activeSavedId: id,
    activeName: entry?.name || payload.name || t("untitled"),
    activeFolder: normalizeFolder(entry?.folder ?? payload.folder),
  }));
  scheduleDraftPersist();
}

export async function openHistory(id) {
  const payload = await storage.get(historyKey(id));
  if (!payload) {
    showToast(t("loadFailed"), "error");
    return;
  }
  applySnapshotToState(payload);
  update((s) => ({ ...s, activeSavedId: null, activeName: "", activeFolder: "" }));
  // 历史记录不保存 proto 源码，文件模式下重新打开会缺文件；先说明再让用户导入。
  if (payload.grpc?.schemaMode === "file" && !payload.grpc?.protoFiles?.length) {
    showToast(t("historyProtoMissing"), "warn");
  }
  scheduleDraftPersist();
}

export async function deleteSaved(id) {
  await storage.remove(savedKey(id));
  const savedIndex = current().savedIndex.filter((item) => item.id !== id);
  update((s) => ({
    ...s,
    savedIndex,
    ...(s.activeSavedId === id ? { activeSavedId: null, activeName: "", activeFolder: "" } : {}),
  }));
  await persistSavedIndex(savedIndex);
}

export async function moveSaved(id, folder) {
  const target = normalizeFolder(folder);
  const savedIndex = current().savedIndex.map((item) => (item.id === id ? { ...item, folder: target } : item));
  const record = await storage.get(savedKey(id));
  if (record && typeof record === "object") {
    await storage.set(savedKey(id), { ...record, folder: target });
  }
  let folderIndex = current().folderIndex;
  if (target) {
    folderIndex = ensureFolderPath(folderIndex, target);
    await persistFolders(folderIndex);
  }
  update((s) => ({
    ...s,
    savedIndex,
    folderIndex,
    ...(s.activeSavedId === id ? { activeFolder: target } : {}),
  }));
  await persistSavedIndex(savedIndex);
  expandFolder(target);
  showToast(t("movedToast", { folder: target || t("ungrouped") }), "ok");
}

export async function clearHistory() {
  const historyIndex = current().historyIndex;
  if (!historyIndex.length) return;
  for (const entry of historyIndex) await storage.remove(historyKey(entry.id));
  update((s) => ({ ...s, historyIndex: [] }));
  await storage.set("history.index", []);
  showToast(t("historyCleared"), "ok");
}

/**
 * 历史记录里不保存 proto 文件正文。
 *
 * 宿主存储整库只有 1 MiB，而每次调用都会写一条历史；把最多 160 KiB 的 proto 源码
 * 复制 30 份会直接挤爆存储。重新打开历史时提示用户重新导入即可，saved 请求不受影响。
 */
function historySnapshot(payload) {
  if (!payload.grpc?.protoFiles?.length) return payload;
  return { ...payload, grpc: { ...payload.grpc, protoFiles: [] } };
}

/** 记录一条历史。相同内容连续发送时不重复记录。 */
async function addHistory(rawPayload) {
  let payload = historySnapshot(rawPayload);
  // WS 没有 method/body，URL 与握手头就是它的全部身份：签名必须带上 ws 块，
  // 否则连两个不同地址会被误判成"重复发送"而不记历史。
  const signature = JSON.stringify({
    protocol: payload.protocol,
    http: payload.http,
    grpc: payload.grpc,
    ws: payload.ws,
  });
  const index = current().historyIndex;
  if (index[0] && index[0].signature === signature) return;

  // 超过宿主单值上限时先保留摘要、砍掉正文（见 fitHistoryPayload），
  // 砍完仍写不进去才跳过并提示——绝不静默丢弃。
  const fitted = fitHistoryPayload(payload, SAVE_LIMIT);
  payload = fitted.payload;
  const truncated = fitted.truncated;

  const id = uid();
  const stored = await storage.set(historyKey(id), payload);
  if (!stored) {
    // 连砍掉正文都写不进去：必须让用户知道这条记录没留下来。
    showToast(t("historySaveFailed"), "warn");
    return;
  }

  const historyIndex = [
    {
      id,
      protocol: payload.protocol,
      method: requestMethod(payload),
      summary: summarize(payload, t("untitled")),
      signature,
      at: Date.now(),
    },
    ...index,
  ];
  while (historyIndex.length > HISTORY_LIMIT) {
    const removed = historyIndex.pop();
    await storage.remove(historyKey(removed.id));
  }
  update((s) => ({ ...s, historyIndex }));
  await storage.set("history.index", historyIndex);
  if (truncated) showToast(t("historyBodyTruncated"), "warn");
}

// ---------------------------------------------------------------------------
// 目录
// ---------------------------------------------------------------------------

export async function createFolder(parent, name) {
  const base = normalizeFolder(parent);
  const path = normalizeFolder(base ? `${base}/${name}` : name);
  if (!path) return false;
  const folderIndex = ensureFolderPath(current().folderIndex, path);
  update((s) => ({ ...s, folderIndex }));
  await persistFolders(folderIndex);
  expandFolder(base);
  showToast(t("createdFolderToast", { name: path }), "ok");
  return true;
}

/** 删除目录及其下所有请求。 */
/**
 * 把目录（连同整棵子树）移动到另一个目录下。
 *
 * - 目标为空字符串表示移到根（未分组同级），只改目录层级，不动其中的请求归属语义。
 * - 不能移到自己或自己的子孙目录下，否则会把子树挂成环。
 * - 目录里所有请求的 folder 前缀要一起重写，否则请求会留在旧的路径下变成孤儿。
 */
export async function moveFolder(path, targetParent) {
  const source = normalizeFolder(path);
  if (!source) return false;
  const parent = normalizeFolder(targetParent);

  // 目标不能是自身或自身的子孙。
  if (parent === source || parent.startsWith(`${source}/`)) return false;

  const baseName = source.slice(source.lastIndexOf("/") + 1);
  const nextPath = parent ? `${parent}/${baseName}` : baseName;
  if (nextPath === source) return false;

  const s = current();
  const prefix = `${source}/`;

  const remap = (folder) => {
    const value = normalizeFolder(folder);
    if (value === source) return nextPath;
    if (value.startsWith(prefix)) return `${nextPath}/${value.slice(prefix.length)}`;
    return value;
  };

  // 目录索引：重写被移动子树里的每一项。
  const folderIndex = s.folderIndex.map(remap);
  const normalized = [...new Set(folderIndex.map(normalizeFolder).filter(Boolean))].sort((a, b) => a.localeCompare(b));
  const withParents = ensureFolderPath(normalized, nextPath);

  // 请求索引与各自的记录都跟着改。
  const movedItems = s.savedIndex.filter((item) => {
    const value = normalizeFolder(item.folder);
    return value === source || value.startsWith(prefix);
  });
  for (const item of movedItems) {
    const record = await storage.get(savedKey(item.id));
    if (record && typeof record === "object") {
      await storage.set(savedKey(item.id), { ...record, folder: remap(item.folder) });
    }
  }
  const savedIndex = s.savedIndex.map((item) =>
    movedItems.some((moved) => moved.id === item.id) ? { ...item, folder: remap(item.folder) } : item,
  );

  // 折叠状态跟着新路径走，避免展开状态错位。
  collapsedFolders.update((set) => {
    const next = new Set();
    for (const candidate of set) next.add(remap(candidate));
    return next;
  });

  update((st) => ({
    ...st,
    savedIndex,
    folderIndex: withParents,
    ...(st.activeFolder === source || st.activeFolder.startsWith(prefix)
      ? { activeFolder: remap(st.activeFolder) }
      : {}),
  }));

  await persistSavedIndex(savedIndex);
  await persistFolders(withParents);
  expandFolder(parent);
  showToast(t("movedFolderToast", { name: nextPath }), "ok");
  return true;
}

/** 删除目录及其下所有请求。 */
export async function deleteFolder(path) {
  const target = normalizeFolder(path);
  if (!target) return false;
  const prefix = `${target}/`;
  const s = current();
  const removedItems = s.savedIndex.filter((item) => {
    const itemFolder = normalizeFolder(item.folder);
    return itemFolder === target || itemFolder.startsWith(prefix);
  });

  for (const item of removedItems) await storage.remove(savedKey(item.id));

  const removedIds = new Set(removedItems.map((item) => item.id));
  const savedIndex = s.savedIndex.filter((item) => !removedIds.has(item.id));
  const folderIndex = s.folderIndex.filter((candidate) => {
    const value = normalizeFolder(candidate);
    return value !== target && !value.startsWith(prefix);
  });

  collapsedFolders.update((set) => {
    const next = new Set();
    for (const candidate of set) {
      if (candidate === target || candidate.startsWith(prefix)) continue;
      next.add(candidate);
    }
    return next;
  });

  update((st) => {
    const next = { ...st, savedIndex, folderIndex };
    if (st.activeSavedId && removedIds.has(st.activeSavedId)) {
      next.activeSavedId = null;
      next.activeName = "";
      next.activeFolder = "";
    } else if (st.activeFolder === target || st.activeFolder.startsWith(prefix)) {
      next.activeFolder = folderParent(target);
    }
    return next;
  });

  await persistSavedIndex(savedIndex);
  await persistFolders(folderIndex);
  showToast(t("deletedFolderToast", { name: target }), "ok");
  return true;
}

/** 待删除目录的统计信息，供确认框展示。 */
export function folderDeleteStats(path) {
  const target = normalizeFolder(path);
  const prefix = `${target}/`;
  const s = current();
  const requests = s.savedIndex.filter((item) => {
    const folder = normalizeFolder(item.folder);
    return folder === target || folder.startsWith(prefix);
  }).length;
  const folders = collectFolders(s.folderIndex, s.savedIndex).filter((candidate) => candidate.startsWith(prefix)).length;
  return { requests, folders };
}

// ---------------------------------------------------------------------------
// 集合导入 / 导出
// ---------------------------------------------------------------------------
//
// 解析与生成都在 sidecar（internal/collection）：YAML、$ref、schema 归一化在 Go 里
// 更可控，前端只负责预览、选择目标目录与冲突策略，以及把结果一次性写进存储。

/** 读取并解析一个集合文件，只生成预览，不写存储。 */
export async function parseCollectionFile(entry) {
  if (!host.available || current().importing) return false;
  const name = String(entry?.name || "").trim() || "collection";
  if (entry?.error === "size" || byteLength(String(entry?.content || "")) > COLLECTION_FILE_LIMIT) {
    showToast(t("collectionTooLarge", { size: formatBytes(COLLECTION_FILE_LIMIT) }), "error");
    return false;
  }
  if (entry?.error || !String(entry?.content || "").trim()) {
    showToast(t("collectionUnreadable", { name }), "error");
    return false;
  }

  update((s) => ({ ...s, importing: true }));
  try {
    const data = await host.invoke(
      "collection/parse",
      { fileName: name, content: entry.content },
      { timeoutMs: 60000 },
    );
    const plan = data?.plan;
    if (!plan || !Array.isArray(plan.requests)) {
      showToast(t("collectionParseFailed"), "error");
      return false;
    }
    if (plan.requests.length > COLLECTION_REQUEST_LIMIT) {
      showToast(t("collectionTooManyRequests", { limit: COLLECTION_REQUEST_LIMIT }), "error");
      return false;
    }
    if (!plan.requests.length) {
      showToast(t("collectionNoRequests"), "warn");
      return false;
    }
    update((s) => ({ ...s, importPreview: { fileName: name, plan } }));
    return true;
  } catch (error) {
    // 后端的解析错误带行号与原因，原样展示比包一层"导入失败"更有用。
    showToast(errorMessage(error, t("collectionParseFailed")), "error");
    return false;
  } finally {
    update((s) => ({ ...s, importing: false }));
  }
}

/** 放弃预览；不写任何数据。 */
export function cancelImportPreview() {
  update((s) => ({ ...s, importPreview: null }));
}

function joinFolderPath(base, folder) {
  const left = normalizeFolder(base);
  const right = normalizeFolder(folder);
  if (!left) return right;
  if (!right) return left;
  return `${left}/${right}`;
}

/**
 * 把预览里的请求一次性写进侧栏。
 *
 * conflict 默认 copy（重名加序号），另一条可选策略是 skip（跳过重名）。
 * 整批先算好再写；任何一条写失败都把已写的删掉，不留下半套数据。
 */
export async function applyImportPlan(options = {}) {
  const preview = current().importPreview;
  if (!preview || current().importing) return false;
  const plan = preview.plan;
  const targetFolder = normalizeFolder(options.folder);
  const conflict = options.conflict === "skip" ? "skip" : "copy";
  const taken = new Set(current().savedIndex.map((item) => `${normalizeFolder(item.folder)}\u0000${item.name}`));

  const records = [];
  let skipped = 0;
  let totalBytes = 0;
  for (const request of plan.requests) {
    const folder = joinFolderPath(targetFolder, request.folder);
    const baseName = String(request.name || "").trim() || t("untitled");
    let name = baseName;
    let key = `${folder}\u0000${name}`;
    if (taken.has(key)) {
      if (conflict === "skip") {
        skipped += 1;
        continue;
      }
      let index = 2;
      while (taken.has(`${folder}\u0000${baseName} (${index})`)) index += 1;
      name = `${baseName} (${index})`;
      key = `${folder}\u0000${name}`;
    }
    taken.add(key);

    const snapshot = applySnapshot(
      { protocol: request.protocol, http: request.http, grpc: request.grpc },
      current().settings,
    );
    const record = { ...snapshot, name, folder };
    let size = 0;
    try {
      size = byteLength(JSON.stringify(record));
    } catch {
      showToast(t("importFailed"), "error");
      return false;
    }
    if (size > SAVE_LIMIT) {
      showToast(t("importRequestTooLarge", { name, size: formatBytes(SAVE_LIMIT) }), "error");
      return false;
    }
    totalBytes += size;
    records.push({ id: uid(), record, name, folder });
  }

  if (totalBytes > IMPORT_TOTAL_LIMIT) {
    showToast(
      t("importTooLarge", { total: formatBytes(totalBytes), limit: formatBytes(IMPORT_TOTAL_LIMIT) }),
      "error",
    );
    return false;
  }
  if (!records.length) {
    showToast(t("importAllSkipped"), "warn");
    return false;
  }

  // 逐条写入；失败时回滚已经写入的键。宿主的 storage 没有事务，这是能做到的
  // 最接近"整批成功或整批不写"的处理。
  update((cur) => ({ ...cur, importing: true }));
  const written = [];
  try {
    for (const item of records) {
      const stored = await storage.set(savedKey(item.id), item.record);
      if (!stored) throw new Error("storage rejected the write");
      written.push(item.id);
    }
  } catch {
    for (const id of written) await storage.remove(savedKey(id));
    update((cur) => ({ ...cur, importing: false }));
    showToast(t("importFailed"), "error");
    return false;
  }

  const s = current();
  let folderIndex = s.folderIndex;
  for (const item of records) folderIndex = ensureFolderPath(folderIndex, item.folder);
  // 空目录也要建出来：预览里列了 N 个目录，导入后侧栏只少几个的话，
  // 用户会以为导入不完整（Postman 的空目录是合法的组织结构）。
  for (const folder of Array.isArray(plan.folders) ? plan.folders : []) {
    folderIndex = ensureFolderPath(folderIndex, joinFolderPath(targetFolder, folder));
  }
  const savedIndex = [
    ...records.map((item) => ({
      id: item.id,
      name: item.name,
      folder: item.folder,
      protocol: item.record.protocol,
      method: requestMethod(item.record),
      summary: summarize(item.record, t("untitled")),
      updatedAt: Date.now(),
    })),
    ...s.savedIndex,
  ];

  update((cur) => ({ ...cur, savedIndex, folderIndex, importPreview: null, importing: false }));
  await persistSavedIndex(savedIndex);
  await persistFolders(folderIndex);
  expandFolder(targetFolder);

  // 集合级变量（Postman 的 collection variable）导入成新环境并选中：
  // {{baseUrl}} 这类 URL 从第一条请求起就能直接发送。
  let environment = null;
  if (Array.isArray(plan.variables) && plan.variables.length) {
    environment = createEnvironmentFromImport(plan.title, plan.variables);
  }

  // 一次导入只留一条轻提示：环境是否建成功、丢了几个变量、跳过了几条重名，
  // 都合并到同一句里，避免后一条把前一条覆盖掉。
  const imported = records.length;
  let message;
  let tone = "ok";
  if (environment?.name) {
    message = environment.dropped
      ? t("importedWithEnvironmentPartial", {
          count: imported,
          environment: environment.name,
          dropped: environment.dropped,
        })
      : t("importedWithEnvironment", { count: imported, environment: environment.name });
    tone = environment.dropped ? "warn" : "ok";
  } else if (environment) {
    message = t("importedButEnvironmentSkipped", { count: imported, variables: environment.skipped });
    tone = "warn";
  } else {
    message = t("importedToast", { count: imported });
  }
  // 跳过条数以前会被"已建环境"那条覆盖掉；这里合并进同一句，用户一次看全。
  if (skipped) {
    message += t("importSkippedSuffix", { skipped });
    tone = "warn";
  }
  showToast(message, tone);
  return true;
}

/**
 * 把导入计划里的变量写成一个新环境，并切换过去。
 *
 * 变量本身不可用时（非法名、单值超长、条数超限）只放弃这个环境，不阻断请求导入：
 * 集合里的请求仍然有价值，用户可以在变量面板里手工补齐，比整批失败更好。
 */
function createEnvironmentFromImport(name, rows) {
  const normalized = [];
  let dropped = 0;
  for (const row of rows) {
    const variableName = String(row?.name || "").trim();
    if (!variableName || variableNameIssue(variableName)) {
      dropped += 1;
      continue;
    }
    normalized.push({
      name: variableName,
      value: row.value === undefined || row.value === null ? "" : String(row.value),
      // 后端用 disabled 表达停用（缺省即启用）；secret 保持标记，导出时仍会被过滤。
      enabled: row?.disabled !== true,
      secret: row?.secret === true,
    });
    if (variableRowsIssue(normalized)) {
      normalized.pop();
      dropped += 1;
    }
  }
  if (!normalized.length) {
    // 返回值告诉调用方"请求导入成功、但变量没建成"，由调用方合并成一条提示。
    return { id: "", name: "", skipped: rows.length, dropped: 0 };
  }
  const variables = current().variables;
  const id = uid();
  const label = uniqueEnvironmentName(
    String(name || "").trim() || t("importedEnvironment"),
    variables.environments,
  );
  patchVariables({
    ...variables,
    environments: [...variables.environments, { id, name: label, variables: normalized }],
    activeEnvironmentId: id,
  });
  return { id, name: label, skipped: 0, dropped };
}

/** 导出单条已保存请求时用的快照裁剪：只保留集合文件能表达的字段。 */
function exportSnapshotItem(entry, record) {
  const snapshot = applySnapshot(record, current().settings);
  const item = {
    name: entry?.name || record?.name || t("untitled"),
    folder: normalizeFolder(entry?.folder ?? record?.folder),
    protocol: snapshot.protocol,
  };
  if (snapshot.protocol === "http") item.http = exportHttpPayload(snapshot.http);
  return item;
}

function exportHttpPayload(http) {
  const kv = (rows) =>
    (Array.isArray(rows) ? rows : [])
      .filter((row) => row && row.enabled !== false && String(row.name || "").trim())
      .map((row) => ({ name: String(row.name).trim(), value: String(row.value ?? "") }));
  return {
    method: http.method,
    url: http.url,
    params: kv(http.params),
    headers: kv(http.headers),
    bodyType: http.bodyType,
    bodyText: http.bodyText,
    // 文件行没有内容可写进集合文件；后端会把它记成"文件部件已跳过"。
    formRows: (Array.isArray(http.formRows) ? http.formRows : [])
      .filter((row) => row && row.enabled !== false)
      .map((row) => ({
        kind: row.kind === "file" ? "file" : "text",
        name: String(row.name || ""),
        value: row.kind === "file" ? "" : String(row.value ?? ""),
      })),
  };
}

/** Postman 集合级变量取当前环境的启用项；没有环境时退回全局变量。 */
/**
 * 把某个环境（不传则用当前生效环境）整理成可导出的变量行。
 *
 * 停用的行与没有说话名字的行跳过；secret 的值在导出侧会被过滤掉，这里保留标记。
 */
function exportVariableRows(variables, scope) {
  if (!scope) return [];
  // "global" 是显式选择的全局变量；其余按环境 id 找，找不到就返回空：
  // 宁可少带变量，也不要把全局变量当成那个环境导出去。
  const rows =
    scope === "global"
      ? variables.globals
      : variables.environments.find((item) => item.id === scope)?.variables;
  return (Array.isArray(rows) ? rows : [])
    .filter((row) => row && row.enabled !== false && String(row.name || "").trim())
    .map((row) => ({ name: String(row.name).trim(), value: String(row.value ?? ""), secret: row.secret === true }));
}

/**
 * 导出文档的标题（OpenAPI 的 info.title / Postman 的集合名）。
 *
 * 只选了一条就用请求名；选中的接口都在同一个目录里就用目录名；
 * 其余情况用插件名兜底，避免出现"导出 3 条"这种当标题的废话。
 */
function defaultExportTitle(entries) {
  if (entries.length === 1) return entries[0].name || t("appName");
  const folders = new Set(entries.map((entry) => normalizeFolder(entry.folder)));
  if (folders.size === 1) {
    const only = [...folders][0];
    if (only) return only.split("/").filter(Boolean).pop() || t("appName");
  }
  return t("appName");
}

/**
 * 生成并保存导出文件。
 *
 * requestIds：要导出的已保存请求 id；顺序按侧栏顺序，空数组视为无效。
 * 需要读每条请求的完整快照，所以这里是异步的；写文件或复制失败时不留下半份状态。
 *
 * 成功时返回 `{ exported, skipped, warnings, delivery }`：调用方（导出弹窗）要靠
 * skipped 把"哪些请求没导出去"列出来，只给一个布尔值会让用户看不到跳过项。
 */
export async function buildCollectionExport(options = {}) {
  if (!host.available || current().exporting) return null;
  const target = ["openapi3", "swagger2", "postman"].includes(options.target)
    ? options.target
    : "openapi3";
  const s = current();
  const wanted = new Set(
    (Array.isArray(options.requestIds) ? options.requestIds : []).map((id) => String(id)),
  );
  const entries = s.savedIndex.filter((entry) => wanted.has(entry.id));
  const items = [];

  // 按侧栏顺序读取，导出文件里的顺序才和界面一致；读不到的条目跳过，
  // 最后只要有一条成功就继续导，不因为单条损坏把整次导出废掉。
  for (const entry of entries) {
    const record = await storage.get(savedKey(entry.id));
    if (record) items.push(exportSnapshotItem(entry, record));
  }

  if (!items.length) {
    // 选中的接口在存储里读不出来：和"侧栏本来就是空的"是两回事，别用同一句话误导用户。
    showToast(entries.length ? t("exportReadFailed") : t("exportEmpty"), entries.length ? "error" : "warn");
    return null;
  }
  // 整份快照随一条 JSON-RPC 消息过桥；超过桥接上限时先拦，避免调用层报一个
  // 与"导出"无关的超时/体积错误。
  try {
    if (byteLength(JSON.stringify(items)) > BRIDGE_BODY_LIMIT) {
      showToast(t("exportTooLarge", { size: formatBytes(BRIDGE_BODY_LIMIT) }), "error");
      return null;
    }
  } catch {
    showToast(t("exportFailed"), "error");
    return null;
  }

  const title = String(options.title || "").trim() || defaultExportTitle(entries);
  // 变量是可选附件：选了环境（或显式选「全局变量」）就整份跟着文档走，不选就是空。
  const scope = String(options.environmentId || "");
  const variables = scope ? exportVariableRows(s.variables, scope) : [];

  update((cur) => ({ ...cur, exporting: true }));
  try {
    const result = await host.invoke(
      "collection/build",
      { target, syntax: options.syntax === "yaml" ? "yaml" : "json", title, items, variables },
      { timeoutMs: 60000 },
    );
    const exported = Number(result?.exported) || 0;
    const skipped = Array.isArray(result?.skipped) ? result.skipped : [];
    const secretsOmitted = Number(result?.secretsOmitted) || 0;
    if (!exported) {
      // 一条都导不出来：不写空文件，把原因（每种格式支持的请求各不相同）留在结果面板里。
      showToast(t("exportNothingSuitable"), "warn");
      return {
        target,
        exported: 0,
        skipped,
        warnings: Array.isArray(result?.warnings) ? result.warnings : [],
        secretsOmitted,
        delivery: "",
      };
    }
    const content = String(result?.content || "");
    if (!content.trim()) {
      showToast(t("exportFailed"), "error");
      return null;
    }
    const fileName = String(result.fileName || "collection.json");
    // MIME 跟着扩展名走：YAML 存成 application/yaml，系统才会用对的工具打开。
    const contentType = /\.ya?ml$/i.test(fileName) ? "application/yaml" : "application/json";
    const delivery = await saveOrCopyText(fileName, content, contentType);
    if (delivery === "canceled") return null;
    if (delivery === "failed") {
      showToast(t("exportFailed"), "error");
      return null;
    }
    const skippedCount = skipped.length;
    let message;
    let tone = "ok";
    if (skippedCount) {
      message = t("exportedWithSkips", { count: exported, skipped: skippedCount });
      tone = "warn";
    } else if (delivery === "copied") {
      message = t("exportedCopied", { count: exported });
    } else {
      message = t("exportedToast", { count: exported });
    }
    // secret 永远不进导出物，但"少了几个变量"必须说出来，否则用户导入后才发现变量缺值。
    if (secretsOmitted) {
      message += t("exportSecretsOmittedSuffix", { count: secretsOmitted });
      tone = "warn";
    }
    showToast(message, tone);
    return {
      target,
      exported,
      skipped,
      warnings: Array.isArray(result.warnings) ? result.warnings : [],
      secretsOmitted,
      delivery,
    };
  } catch (error) {
    showToast(errorMessage(error, t("exportFailed")), "error");
    return null;
  } finally {
    update((cur) => ({ ...cur, exporting: false }));
  }
}

// ---------------------------------------------------------------------------
// 发送请求
// ---------------------------------------------------------------------------

/**
 * 开始一次请求。
 *
 * mode 决定加载态走 sending 还是 discovering；两者互斥，保证同一时间只有一个
 * 可终止的请求，取消按钮不会定位到错的 requestId。
 */
function beginRun(protocol, mode) {
  runSeq += 1;
  clearTimeout(cancelTimer);
  cancelTimer = null;
  const run = { id: uid(), protocol, mode, seq: runSeq };
  activeRun = run;
  update((s) => ({
    ...s,
    sending: mode === "send",
    discovering: mode === "discover",
    canceling: false,
    response: { protocol, kind: "loading" },
    responseTab: "body",
  }));
  return run;
}

function isCurrentRun(run) {
  return Boolean(activeRun) && activeRun.seq === run.seq;
}

/** 收尾一次请求。被终止或被新请求取代的迟到结果在这里被丢弃。 */
function finishRun(run, response) {
  if (!isCurrentRun(run)) return;
  clearTimeout(cancelTimer);
  cancelTimer = null;
  activeRun = null;
  update((s) => ({ ...s, sending: false, discovering: false, canceling: false, response }));
}

/**
 * 终止当前请求。
 *
 * 取消走另一条 RPC：sidecar 的 JSON-RPC 分发是并发的，因此它能打断正在阻塞的
 * http/send 或 grpc/invoke。原请求随后会以 canceled 错误返回，由 finishRun 收尾。
 */
export async function cancelCurrentRequest() {
  const run = activeRun;
  const s = current();
  // 事件流 / WebSocket 已经建好：终止是关会话，不是取消一次早就结束的请求。
  if (s.stream.kind === "sse" && s.stream.id && !s.sending) return stopHttpStream();
  if (s.stream.kind === "ws" && s.stream.id && !s.sending) return closeWs();
  if (!run || s.canceling || (!s.sending && !s.discovering) || !host.available) return false;

  update((st) => ({ ...st, canceling: true }));
  clearTimeout(cancelTimer);
  cancelTimer = setTimeout(() => {
    if (!isCurrentRun(run)) return;
    // 兜底：终止 RPC 或原请求迟迟不返回时也要退出加载态，
    // 否则"点了取消还是卡住"。迟到结果会因为 activeRun 已清空而被丢弃。
    activeRun = null;
    runSeq += 1;
    update((st) => ({
      ...st,
      sending: false,
      discovering: false,
      canceling: false,
      response: { protocol: run.protocol, kind: "error", errorKind: "canceled", error: t("requestCanceled") },
    }));
  }, CANCEL_SETTLE_MS);

  try {
    await host.invoke("request/cancel", { requestId: run.id }, { timeoutMs: CANCEL_RPC_TIMEOUT_MS });
    return true;
  } catch (error) {
    // 请求可能刚好已经结束，此时没必要弹错误；仍然在跑的话让兜底计时器
    // 继续走，避免终止 RPC 自己失败后又永久停在加载态。
    if (isCurrentRun(run)) {
      update((st) => ({ ...st, canceling: false }));
      showToast(errorMessage(error, t("cancelFailed")), "error");
    }
    return false;
  }
}

/**
 * 校验 HTTP 表单并组装 `http/send` / `http/download/start` 共用的参数。
 *
 * 下载只是把响应写进本地文件，请求本身的合法性与发送完全一致，所以校验只保留一份：
 * 两边各写一遍迟早会漂移出"能发不能下"这种怪现象。返回 null 表示校验没通过（提示已弹）。
 */
function buildHttpSendParams(s, { allowInvalidJson = false } = {}) {
  // 变量只在这里展开：状态、草稿、历史里始终是模板原文，sidecar 只收最终值。
  const resolved = resolveHttpTemplates(s.http, activeVariables(s.variables));
  if (resolved.missing.length) {
    showMissingVariables(resolved.missing);
    return null;
  }
  const http = resolved.http;

  if (!http.url.trim()) {
    showToast(t("needUrl"), "warn");
    return null;
  }
  const url = buildRequestUrl(http.url, http.params);
  if (!url) {
    showToast(t("invalidUrl"), "error");
    return null;
  }

  // 文件内容暂存在 sidecar 里：恢复自快照的文件只有元数据，必须重新选择后才能发。
  if (http.bodyType === "multipart") {
    const entries = formFileEntries(http.formRows);
    if (entries.some((entry) => entry.file.status === "staging")) {
      showToast(t("formFileStaging"), "warn");
      return null;
    }
    const missing = entries.find((entry) => !entry.file.uploadId);
    if (missing) {
      showToast(t("formFileMissing", { name: missing.file.fileName }), "warn");
      return null;
    }
    if (entries.length > MULTIPART_FILE_COUNT_LIMIT) {
      showToast(t("formTooManyFiles", { limit: MULTIPART_FILE_COUNT_LIMIT }), "error");
      return null;
    }
    const totalBytes = multipartTotalBytes(http.formRows);
    if (totalBytes > MULTIPART_TOTAL_LIMIT) {
      showToast(
        t("formFilesTotalTooLarge", {
          total: formatBytes(totalBytes),
          limit: formatBytes(MULTIPART_TOTAL_LIMIT),
        }),
        "error",
      );
      return null;
    }
  }

  // JSON 正文语法有问题时先拦住：发出去只会换一个 400，不如在这里定位到行列。
  if (!allowInvalidJson && normalizeBodyType(http.bodyType) === "json") {
    const issue = jsonIssue(http.bodyText);
    if (issue) {
      update((cur) => ({ ...cur, bodyIssue: issue }));
      // 变量替换把正文改坏了，和用户自己写错 JSON 是两回事，提示要能区分。
      showToast(http.bodyText !== s.http.bodyText ? t("invalidJsonAfterVariables") : t("invalidJson"), "error");
      return null;
    }
  }

  const headers = buildHeaders(http.headers, httpContentType(http));
  const timeoutMs = clampNumber(http.timeoutMs, HTTP_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX);
  const bodyParams = buildBodyParams(http);
  if (byteLength(bodyParams.bodyText) > BRIDGE_BODY_LIMIT) {
    showToast(t("bodyTooLarge"), "error");
    return null;
  }
  // 文件走分块暂存，但文本字段仍随 http/send 一次性过桥；字段过多/过长时提前拦。
  if (bodyParams.multipart && byteLength(JSON.stringify(bodyParams.multipart.fields)) > BRIDGE_BODY_LIMIT) {
    showToast(t("bodyTooLarge"), "error");
    return null;
  }

  const payload = toSnapshot(s);
  const params = {
    method: http.method,
    url,
    headers,
    ...bodyParams,
    timeoutMs,
    followRedirects: http.followRedirects !== false,
    skipTlsVerify: Boolean(http.skipTlsVerify),
  };
  return { params, payload };
}

/** 缺失变量统一提示：点名到具体变量，并说明请求没有发出去。 */
function showMissingVariables(missing) {
  const names = missing.slice(0, 8).join(t("listSeparator"));
  const suffix = missing.length > 8 ? t("variablesMissingMore", { count: missing.length - 8 }) : "";
  showToast(t("variablesMissing", { names: `${names}${suffix}` }), "warn");
}

/**
 * 发送当前 HTTP 请求。
 *
 * `force` 用于「仍然发送」：跳过 JSON 语法校验，其余校验（URL、文件暂存、体积上限）
 * 照旧——那些是发不出去的硬错误，不该被绕过。
 */
export async function sendHttp({ force = false } = {}) {
  const s = current();
  if (s.sending || s.discovering || !host.available) return false;

  const built = buildHttpSendParams(s, { allowInvalidJson: force });
  if (!built) return false;
  const { params, payload } = built;
  clearBodyIssue();

  // 重发前先关掉上一条事件流，避免 sidecar 里留着没人认领的会话。
  const previous = current().stream;
  if (previous.id) void closeStreamOnBackend(streamProtocol(previous.kind), previous.id);
  streamGen += 1;
  update((st) => ({ ...st, stream: createStreamState() }));

  const run = beginRun("http", "send");
  const started = performance.now();
  try {
    const data = await host.invoke(
      "http/send",
      { ...params, requestId: run.id },
      { timeoutMs: Math.min(118000, params.timeoutMs + 5000) },
    );
    // 服务端返回事件流：响应本身已经完成，正文改由 wait 循环增量接收。
    if (data?.stream?.streamId) {
      beginHttpStream(data);
    } else {
      finishRun(run, { protocol: "http", kind: "done", data, elapsedMs: Math.round(performance.now() - started) });
    }
  } catch (error) {
    const message = errorMessage(error, t("requestFailed"));
    if (message.includes("Upload has expired")) {
      invalidateFormUploads();
      showToast(t("formFileExpired"), "warn");
    }
    finishRun(run, {
      protocol: "http",
      kind: "error",
      error: message,
      errorKind: describeErrorKind(error),
      elapsedMs: Math.round(performance.now() - started),
    });
  } finally {
    await addHistory(payload);
    scheduleDraftPersist();
  }
  return true;
}

// ---------------------------------------------------------------------------
// 把响应体流式保存为本地文件
// ---------------------------------------------------------------------------
//
// 响应体大小未知（可能几百 MB），所以走「边收边写」：
//   http/download/start  →  循环 { http/download/read → 宿主文件写入 }  →  finish
// 内存里始终只有一块。取消走 http/download/cancel（不是 request/cancel）：它会立刻
// 关掉底层连接，让阻塞中的 read 以 canceled 结束。

/** 开始一次流式保存。复用 sending 表示"有请求在跑"，这样发送/调用都会被挡住。 */
function beginDownload(downloadId, download) {
  downloadSeq += 1;
  const run = { id: downloadId, seq: downloadSeq };
  activeDownload = run;
  update((s) => ({ ...s, sending: true, download }));
  return run;
}

function isCurrentDownload(run) {
  return Boolean(activeDownload) && activeDownload.seq === run.seq;
}

/** 只改 download 这一层：每收一块都要更新进度，不该整份 state 重建。 */
function patchDownload(run, patch) {
  if (!isCurrentDownload(run)) return;
  update((s) => (s.download ? { ...s, download: { ...s.download, ...patch } } : s));
}

/** 收尾一次下载。response 为 undefined 时保留原来的响应（成功 / 用户取消）。 */
function finishDownload(run, response) {
  if (!isCurrentDownload(run)) return;
  activeDownload = null;
  update((s) => ({
    ...s,
    sending: false,
    download: null,
    ...(response === undefined ? {} : { response }),
  }));
}

/** 尽力关掉后端的下载会话；失败一律忽略（会话可能已经结束）。 */
async function cancelBackendDownload(downloadId) {
  if (!downloadId || !host.available) return;
  try {
    await host.invoke("http/download/cancel", { downloadId }, { timeoutMs: CANCEL_RPC_TIMEOUT_MS });
  } catch {
    // 会话可能已经收尾；这里没有需要恢复的用户可见状态。
  }
}

/**
 * 把当前 HTTP 请求的响应体保存成本地文件。
 *
 * 成功时返回 true；用户取消、宿主不支持或请求失败都是 false，其中真正的失败会写进
 * response（和发送失败一样在响应面板里展示），取消只给一条轻提示。
 */
export async function downloadResponse() {
  const s = current();
  if (s.sending || s.discovering || !host.available) return false;
  // 下载只对 HTTP 有意义：gRPC 的响应不是一条可以用 Content-Length 描述的字节流。
  if (s.protocol !== "http") return false;

  const built = buildHttpSendParams(s);
  if (!built) return false;

  if (!host.canSaveFiles()) {
    showToast(t("downloadUnsupported"), "warn");
    return false;
  }

  const { params, payload } = built;
  const downloadId = uid();
  const run = beginDownload(downloadId, {
    // start 返回前先用 URL 猜个名字，避免进度条上什么文件名都没有。
    fileName: fileNameFromUrl(params.url),
    contentType: "",
    receivedBytes: 0,
    totalBytes: -1,
    canceling: false,
  });

  const started = performance.now();
  /** @type {Awaited<ReturnType<typeof host.createFileSink>>} */
  let sink = null;
  let fileName = "";
  let received = 0;
  let error = null;
  /** ok | canceled | error */
  let outcome = "ok";
  /** 宿主保存对话框里点了取消：不算错误，也不要提示（用户已经知道结果）。 */
  let silent = false;

  try {
    const data = await host.invoke(
      "http/download/start",
      { ...params, downloadId },
      { timeoutMs: Math.min(118000, params.timeoutMs + 5000) },
    );

    if (!isCurrentDownload(run)) {
      // 期间已经被取消 / 被新请求取代：后端会话已经建好，必须自己关掉。
      await cancelBackendDownload(downloadId);
      silent = true;
      outcome = "canceled";
      return false;
    }

    const contentLength = Number(data?.contentLength);
    const totalBytes = Number.isFinite(contentLength) && contentLength > 0 ? Math.round(contentLength) : -1;
    fileName = String(data?.fileName || "") || current().download?.fileName || "";
    patchDownload(run, { fileName, contentType: String(data?.contentType || ""), totalBytes });

    // 保存对话框还没弹出来就被取消：不要再弹对话框，也不该继续拉数据。
    if (current().download?.canceling) {
      outcome = "canceled";
      return false;
    }

    sink = await host.createFileSink({
      name: data?.fileName,
      contentType: data?.contentType,
      size: contentLength,
    });
    if (!sink) {
      // 宿主不支持，或用户在系统保存对话框里取消了：后端会话要立刻关掉。
      silent = true;
      outcome = "canceled";
      return false;
    }
    // 用户在保存对话框期间点了取消：句柄已经拿到，但这一次不该再继续收数据。
    if (current().download?.canceling) {
      outcome = "canceled";
      return false;
    }

    const maxBytes = sink.chunkBytes || DOWNLOAD_CHUNK_DEFAULT;
    while (isCurrentDownload(run)) {
      const read = await host.invoke(
        "http/download/read",
        { downloadId, maxBytes },
        // 桥接超时要比 sidecar 的读空闲超时更宽松：让后端先判定"卡住"并回收会话，
        // 我们拿到的就是带 kind=timeout 的明确错误，而不是桥接层笼统的调用超时。
        { timeoutMs: DOWNLOAD_READ_TIMEOUT_MS + 5000 },
      );
      if (!isCurrentDownload(run)) break;
      const base64 = typeof read?.dataBase64 === "string" ? read.dataBase64 : "";
      // 空块且 eof 是合法的（0 字节响应）；空块且非 eof 不该出现，继续等下一块即可。
      if (base64) received += await sink.write(base64);
      // 后端给的是累计已收字节：比本地计数更接近真实进度，取两者的最大值。
      const reported = Number(read?.receivedBytes);
      patchDownload(run, { receivedBytes: Number.isFinite(reported) && reported > received ? reported : received });
      if (read?.eof) break;
    }
    if (!isCurrentDownload(run)) {
      outcome = "canceled";
      return false;
    }
  } catch (caught) {
    error = caught;
    outcome = "error";
  } finally {
    if (sink) {
      if (outcome === "ok") {
        try {
          await sink.finish();
        } catch (finishError) {
          error = finishError;
          outcome = "error";
        }
      }
      if (outcome !== "ok") await sink.cancel();
    }
    // 只要没成功落盘，后端那边都可能还留着会话；取消是幂等的，重复调没有副作用。
    if (outcome !== "ok") await cancelBackendDownload(downloadId);

    // read 被 http/download/cancel 打断时会报 canceled；用户点取消也走这条路径。
    const canceledByUser = current().download?.canceling === true;
    if (outcome === "error" && (canceledByUser || describeErrorKind(error) === "canceled")) {
      outcome = "canceled";
    }

    finishDownload(
      run,
      outcome === "error"
        ? {
            protocol: "http",
            kind: "error",
            error: errorMessage(error, t("requestFailed")),
            errorKind: describeErrorKind(error),
            elapsedMs: Math.round(performance.now() - started),
          }
        : undefined,
    );

    if (outcome === "ok") {
      showToast(t("downloadSaved", { name: fileName || DOWNLOAD_FALLBACK_NAME, size: formatBytes(received) }), "ok");
    } else if (outcome === "canceled" && !silent) {
      showToast(t("downloadCanceled"), "warn");
    }

    await addHistory(payload);
    scheduleDraftPersist();
  }
  return outcome === "ok";
}

/**
 * 取消正在进行的下载。
 *
 * 只发 http/download/cancel 让阻塞中的 read 立刻返回；真正的状态收尾由 downloadResponse
 * 自己做（它才知道已经写了多少、要不要保留旧响应）。不弹错误。
 */
export async function cancelDownload() {
  const s = current();
  const run = activeDownload;
  if (!run || !s.download || s.download.canceling || !host.available) return false;

  update((st) => (st.download ? { ...st, download: { ...st.download, canceling: true } } : st));
  try {
    await host.invoke("http/download/cancel", { downloadId: run.id }, { timeoutMs: CANCEL_RPC_TIMEOUT_MS });
    return true;
  } catch {
    // 会话可能刚好已经结束：原 read 会自己返回，界面不需要额外提示。
    return false;
  }
}

/**
 * 组装 gRPC 连接参数。
 *
 * 传进来的 grpc 可能已经做过变量展开（发送路径），也可以是状态里的原文
 * （只做结构判断）；两者字段形状一致，所以不必复制一份逻辑。
 */
function grpcBaseParams(s, grpc = s.grpc) {
  const fileMode = grpc.schemaMode === "file";
  return {
    target: grpc.target.trim(),
    tls: Boolean(grpc.tls),
    skipTlsVerify: Boolean(grpc.skipTlsVerify),
    timeoutMs: clampNumber(grpc.timeoutMs, GRPC_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX),
    metadata: enabledEntries(grpc.metadata),
    // 只有文件模式才传 proto 源码：反射模式传空数组，避免把上一次导入的内容
    // 悄悄带到另一个服务的调用里。
    useProtoFiles: fileMode,
    protoFiles: fileMode ? s.grpc.protoFiles.map((file) => ({ name: file.name, content: file.content })) : [],
  };
}

/** 展开 gRPC 请求里的变量；missing 非空时由调用方拦下并提示。 */
function resolveGrpcState(s) {
  return resolveGrpcTemplates(s.grpc, activeVariables(s.variables));
}

/** 文件模式没有 target 也能解析；反射模式必须有 target。 */
function grpcSchemaReady(s, base) {
  return base.useProtoFiles ? Boolean(s.grpc.protoFiles.length) : Boolean(base.target);
}

export async function discoverGrpc() {
  const s = current();
  if (s.sending || s.discovering || !host.available) return false;

  const resolved = resolveGrpcState(s);
  if (resolved.missing.length) {
    showMissingVariables(resolved.missing);
    return false;
  }
  const base = grpcBaseParams(s, resolved.grpc);
  if (!grpcSchemaReady(s, base)) {
    showToast(base.useProtoFiles ? t("needProtoFiles") : t("needTarget"), "warn");
    return false;
  }

  const run = beginRun("grpc", "discover");
  try {
    const data = await host.invoke(
      "grpc/services",
      { ...base, requestId: run.id },
      { timeoutMs: Math.min(118000, base.timeoutMs + 5000) },
    );
    const services = Array.isArray(data?.services) ? data.services : [];
    // 发现结果里没有当前服务时会顺移到一个新服务并清空方法：这是隐式换 schema。
    const previousService = current().grpc.service;
    const nextService = services.includes(previousService) ? previousService : services[0] || "";
    if (nextService !== previousService) resetStreamForSchemaChange();
    update((st) => ({
      ...st,
      grpc: {
        ...st.grpc,
        services,
        service: nextService,
        // 同一个服务刷新时保留已选方法，避免每次重新发现都把用户的选择重置成第一个。
        method: nextService === previousService ? st.grpc.method : "",
        methods: [],
      },
    }));

    // 方法列表是第二步 RPC；复用同一个 requestId，终止按钮在这两步之间也能命中。
    if (services.length) await loadGrpcMethods({ requestId: run.id, propagateCancel: true });

    finishRun(run, null);
    showToast(
      services.length ? t("discovered", { count: services.length }) : t("noServices"),
      services.length ? "ok" : "warn",
    );
  } catch (error) {
    const message = errorMessage(error, t("requestFailed"));
    const kind = describeErrorKind(error);
    // 文件模式下服务只能来自当前这批文件：编译失败说明这份列表已经不成立了，
    // 继续显示只会让用户以为还能调用（点了也只会再报同一个编译错误）。
    // 被终止或被新请求取代的迟到失败不写状态，和 finishRun 的丢弃规则保持一致。
    if (isCurrentRun(run) && base.useProtoFiles) clearGrpcSchema();
    finishRun(run, {
      protocol: "grpc",
      kind: "error",
      // 解析 / 发现失败不是"请求失败"，响应面板按这个字段换措辞。
      action: base.useProtoFiles ? "parse" : "discover",
      error: message,
      errorKind: kind,
    });
    if (kind === "canceled") showToast(t("requestCanceled"), "warn");
    // proto 语法错误、缺少 import 等只出现在这里，用提示条保证用户不会漏看。
    else showToast(truncate(message, 180), "error");
  } finally {
    scheduleDraftPersist();
  }
  return true;
}

/**
 * 加载服务的方法列表。
 *
 * options.requestId：由 discoverGrpc 传入时可被终止；为 undefined 时（打开请求后的
 * 静默补齐）不参与终止，避免抢走正在发送的请求的取消目标。
 * options.propagateCancel：为 true 时把"已终止"抛给调用方收尾，而不是在这里静默吞掉。
 */
export async function loadGrpcMethods(options = {}) {
  const s = current();
  if (!s.grpc.service || !host.available) return;
  // 目标里还有未展开的变量时静默返回：这是「打开请求后补齐方法」的路径，
  // 不该因为一条还没填的变量弹错误；真正点调用时会给出明确提示。
  const resolved = resolveGrpcState(s);
  if (resolved.missing.length) return;
  const base = grpcBaseParams(s, resolved.grpc);
  if (!grpcSchemaReady(s, base)) return;
  const identity = grpcIdentity(s);
  try {
    const data = await host.invoke(
      "grpc/methods",
      { ...base, service: s.grpc.service, ...(options.requestId ? { requestId: options.requestId } : {}) },
      { timeoutMs: Math.min(118000, base.timeoutMs + 5000) },
    );
    // 加载期间用户可能已经切到另一个请求，旧请求的结果不能写到新请求上。
    if (grpcIdentity(current()) !== identity) return;
    setGrpcMethods(Array.isArray(data?.methods) ? data.methods : []);
  } catch (error) {
    if (grpcIdentity(current()) !== identity) return;
    const kind = describeErrorKind(error);
    if (kind === "canceled" && options.propagateCancel) throw error;
    setGrpcMethods([]);
    if (!options.silent && kind !== "canceled") showToast(errorMessage(error, t("requestFailed")), "error");
  }
}

let grpcInvokeBusy = false;

export async function invokeGrpc() {
  // 方法补齐在 beginRun 之前，必须自己挡重复点击，否则一次快速双击会发两次调用。
  if (grpcInvokeBusy) return false;
  grpcInvokeBusy = true;
  try {
    return await invokeGrpcInternal();
  } finally {
    grpcInvokeBusy = false;
  }
}

async function invokeGrpcInternal() {
  if (!host.available) return false;
  let s = current();
  if (s.sending || s.discovering) return false;

  // 打开历史记录或草稿后方法信息是异步补的；用户可能抢在补完之前点调用，
  // 这里再等一次，避免把客户端流误判成一元、只发出第一条消息。
  if (!s.grpc.methods.length && s.grpc.service) {
    const identity = grpcIdentity(s);
    await loadGrpcMethods({ silent: true });
    if (grpcIdentity(current()) !== identity) return false;
    s = current();
  }

  const resolved = resolveGrpcState(s);
  if (resolved.missing.length) {
    showMissingVariables(resolved.missing);
    return false;
  }
  const base = grpcBaseParams(s, resolved.grpc);
  if (!base.target) {
    showToast(t("needTarget"), "warn");
    return false;
  }
  if (!s.grpc.service) {
    showToast(t("needService"), "warn");
    return false;
  }
  if (!s.grpc.method) {
    showToast(t("needMethod"), "warn");
    return false;
  }
  if (base.useProtoFiles && !s.grpc.protoFiles.length) {
    showToast(t("needProtoFiles"), "warn");
    return false;
  }

  // 只有客户端流（双向流也带这个标记）会把多条消息全部发出去；
  // 一元与服务端流在协议上只接受一条，这里取第一条，和后端校验保持一致。
  const methodInfo = s.grpc.methods.find((item) => item.name === s.grpc.method);
  const authored = Array.isArray(resolved.grpc.messages) ? resolved.grpc.messages : [""];
  const outgoing = methodInfo?.clientStreaming ? authored : authored.slice(0, 1);

  const messages = [];
  for (const [index, text] of outgoing.entries()) {
    const raw = String(text || "").trim();
    if (!raw) {
      messages.push({});
      continue;
    }
    try {
      messages.push(JSON.parse(raw));
    } catch {
      showToast(t("invalidJsonMessage", { index: index + 1 }), "error");
      return false;
    }
  }
  if (byteLength(JSON.stringify(messages)) > BRIDGE_BODY_LIMIT) {
    showToast(t("bodyTooLarge"), "error");
    return false;
  }

  const payload = toSnapshot(s);
  const run = beginRun("grpc", "send");
  const started = performance.now();
  try {
    const data = await host.invoke(
      "grpc/invoke",
      { ...base, service: s.grpc.service, method: s.grpc.method, messages, requestId: run.id },
      { timeoutMs: Math.min(118000, base.timeoutMs + 5000) },
    );
    finishRun(run, { protocol: "grpc", kind: "done", data, elapsedMs: Math.round(performance.now() - started) });
  } catch (error) {
    finishRun(run, {
      protocol: "grpc",
      kind: "error",
      error: errorMessage(error, t("requestFailed")),
      errorKind: describeErrorKind(error),
      elapsedMs: Math.round(performance.now() - started),
    });
  } finally {
    await addHistory(payload);
    scheduleDraftPersist();
  }
  return true;
}

// ---------------------------------------------------------------------------
// 交互式会话（客户端流 / 双向流）
// ---------------------------------------------------------------------------
//
// 阶段一采用「拉」：每次点击只发一次短 RPC，真正的流由 sidecar 的会话表持有。
// 界面从不直接读网络，wait 只是从 sidecar 的队列里取；这既不需要事件通道，
// 也不会出现"用户不点就收不到"以外的能力缺口。

/** 接收循环的代数。切换请求或重连后旧循环必须失效，否则会把结果写到新会话上。 */
let streamGen = 0;

function streamOf() {
  return current().stream;
}

function patchStream(patch) {
  update((s) => ({ ...s, stream: { ...s.stream, ...patch } }));
}

function pushTimeline(entries) {
  if (!entries.length) return;
  update((s) => {
    const next = appendTimeline(s.stream.timeline, entries);
    return {
      ...s,
      stream: {
        ...s.stream,
        timeline: next.timeline,
        omitted: s.stream.omitted + next.omitted,
        // 有新内容就不再是"刚清空的空列表"，空态提示让位。
        cleared: false,
      },
    };
  });
}

/** 时间线条目带上相对会话开始的毫秒数，界面不用自己算。 */
function timelineEntry(type, payload = {}) {
  const startedAt = current().stream.startedAt;
  return { type, at: startedAt ? Date.now() - startedAt : 0, ...payload };
}

/** 状态名单独展示；这里只保留服务端给的说明，避免同一句 OK 出现两次。 */
function streamStatusText(status) {
  if (!status) return "";
  return String(status.message || "");
}

/**
 * 只在后端还有会话时尽力关闭它。
 *
 * 失败一律忽略：切换请求、关闭面板时不该因为收尾失败弹错误；真正的泄漏由
 * sidecar 的空闲回收兜底。
 */
const STREAM_CLOSE_METHODS = { grpc: "grpc/stream/close", sse: "sse/stream/close", ws: "ws/close" };

/**
 * 会话类型 → 协议键。
 *
 * gRPC 的会话 `kind` 是流的方向（`server|client|bidi`），不是协议名；SSE / WS
 * 的 `kind` 恰好等于协议键。所有"按会话类型选关闭方法"的地方都必须先过这一层，
 * 否则 `bidi` 查不到方法、`sse/stream/close` 这类方法名再查一次表也会落空。
 */
function streamProtocol(kind) {
  if (kind === "sse" || kind === "ws") return kind;
  return kind ? "grpc" : "";
}

/** 会话类型 → 对应的关闭 RPC；未知类型返回空串（不做收尾）。 */
function streamCloseMethod(kind) {
  return STREAM_CLOSE_METHODS[streamProtocol(kind)] || "";
}

/** `protocol` 只接受协议键（`grpc|sse|ws`），调用方先用 streamProtocol 归一化。 */
async function closeStreamOnBackend(protocol, id) {
  const method = STREAM_CLOSE_METHODS[protocol];
  if (!id || !method || !host.available) return;
  try {
    await host.invoke(method, { streamId: id }, { timeoutMs: 5000 });
  } catch {
    // 会话可能已经结束；这里没有需要恢复的用户可见状态。
  }
}

/**
 * 结束本地会话状态，并让在飞的接收循环失效。
 *
 * keepTimeline 为 false 时连时间线一起清空：切换方法 / 服务 / 请求后就该是全新一屏，
 * 留着上一条流的结果只会让人以为它是当前方法的输出。
 */
export function resetStreamSession(note = "", keepTimeline = true) {
  streamGen += 1;
  const previous = streamOf();
  // 用会话自己的类型选关闭方法：setProtocol 可能已经改过 state.protocol。
  if (previous.id) void closeStreamOnBackend(streamProtocol(previous.kind), previous.id);
  update((s) => {
    const timeline = !keepTimeline
      ? []
      : note && previous.timeline.length
        ? [...previous.timeline, { type: "note", at: 0, text: note }]
        : previous.timeline;
    return { ...s, stream: { ...createStreamState(), timeline } };
  });
}

/**
 * 清空时间线，保留会话状态。
 *
 * 会话还在跑时清空，之后到达的消息会继续追加；空列表的文案换成「消息已清空」，
 * 有新内容进来后这个提示会自动让位（见 pushTimeline / applyStreamBatch / applyWsBatch）。
 */
export function clearStreamTimeline() {
  update((s) => (s.stream.timeline.length ? { ...s, stream: clearTimeline(s.stream) } : s));
}

export function patchGrpcStreamOption(patch) {
  update((s) => {
    const stream = { ...s.grpc.stream, ...patch };
    return {
      ...s,
      grpc: {
        ...s.grpc,
        stream: {
          waitMs: clampNumber(stream.waitMs, STREAM_WAIT_DEFAULT, STREAM_WAIT_MIN, STREAM_WAIT_MAX),
          idleTimeoutMs: clampNumber(stream.idleTimeoutMs, STREAM_IDLE_DEFAULT, STREAM_IDLE_MIN, STREAM_IDLE_MAX),
          maxDurationMs: clampNumber(stream.maxDurationMs, STREAM_DURATION_DEFAULT, STREAM_DURATION_MIN, STREAM_DURATION_MAX),
        },
      },
    };
  });
  scheduleDraftPersist();
}

/** 当前方法是否支持逐条发送（客户端流或双向流）。 */
export function isInteractiveMethod(grpc) {
  const info = grpc.methods.find((item) => item.name === grpc.method);
  return Boolean(info?.clientStreaming);
}

/**
 * 建立交互式会话。
 *
 * 和一元调用不同：这里不发送任何消息，只建连接和流。首条消息同样走 send，
 * 这样「消息下标 → outSeq」的映射从第一条开始就是一致的。
 */
export async function connectGrpc() {
  if (!host.available) return false;
  let s = current();
  if (s.stream.state === "connecting" || s.stream.busy) return false;

  if (!s.grpc.methods.length && s.grpc.service) {
    const identity = grpcIdentity(s);
    await loadGrpcMethods({ silent: true });
    if (grpcIdentity(current()) !== identity) return false;
    s = current();
  }

  const resolved = resolveGrpcState(s);
  if (resolved.missing.length) {
    showMissingVariables(resolved.missing);
    return false;
  }
  const base = grpcBaseParams(s, resolved.grpc);
  if (!base.target) {
    showToast(t("needTarget"), "warn");
    return false;
  }
  if (!s.grpc.service) {
    showToast(t("needService"), "warn");
    return false;
  }
  if (!s.grpc.method) {
    showToast(t("needMethod"), "warn");
    return false;
  }
  if (base.useProtoFiles && !s.grpc.protoFiles.length) {
    showToast(t("needProtoFiles"), "warn");
    return false;
  }

  // 旧会话必须显式关闭，否则 sidecar 里会留着一条没人用的流。
  if (s.stream.id) await closeStreamOnBackend("grpc", s.stream.id);
  streamGen += 1;
  const gen = streamGen;

  const options = s.grpc.stream;
  const startedAt = Date.now();
  // 服务端流只有一个请求：它随建流一起发出去，之后只收不发。
  const methodInfo = s.grpc.methods.find((item) => item.name === s.grpc.method);
  let serverMessage;
  if (methodInfo?.serverStreaming && !methodInfo?.clientStreaming) {
    const raw = String(resolved.grpc.messages[0] ?? "").trim();
    if (raw) {
      try {
        serverMessage = JSON.parse(raw);
      } catch {
        showToast(t("invalidJsonMessage", { index: 1 }), "error");
        return false;
      }
    }
  }
  update((st) => ({
    ...st,
    stream: {
      ...createStreamState(),
      state: "connecting",
      startedAt,
      timeline: st.stream.timeline.length
        ? [...st.stream.timeline, { type: "note", at: 0, text: t("streamNewSession") }]
        : st.stream.timeline,
    },
  }));

  try {
    const data = await host.invoke(
      "grpc/stream/open",
      {
        ...base,
        service: s.grpc.service,
        method: s.grpc.method,
        idleTimeoutMs: options.idleTimeoutMs,
        maxDurationMs: options.maxDurationMs,
        ...(serverMessage !== undefined ? { message: serverMessage } : {}),
      },
      { timeoutMs: Math.min(118000, Math.max(20000, base.timeoutMs + 5000)) },
    );
    if (gen !== streamGen) {
      // 建流本身已经成功，只是这期间用户切走了（换方法 / 目标 / 请求）。
      // 这条流已经没有人认领，必须自己关掉，否则 sidecar 里会一直留到空闲超时。
      void closeStreamOnBackend("grpc", String(data?.streamId || ""));
      return false;
    }
    const id = String(data?.streamId || "");
    if (!id) throw new Error(t("streamOpenFailed"));
    const kind = String(data?.kind || "");
    update((st) => ({
      ...st,
      stream: { ...st.stream, id, kind, state: "open", error: null },
    }));
    // 连接成功不弹 toast：响应区头部已经常驻显示状态，再弹一次就是同一句话出现两遍。
    // 双向流与服务端流都要一直收；客户端流要等半关闭之后才有响应。
    if (kind === "bidi" || kind === "server") void receiveStreamLoop(gen, id);
    return true;
  } catch (error) {
    if (gen !== streamGen) return false;
    const message = errorMessage(error, t("streamOpenFailed"));
    update((st) => ({
      ...st,
      stream: { ...st.stream, id: "", state: "error", error: message },
    }));
    pushTimeline([timelineEntry("error", { text: message })]);
    showToast(message, "error");
    return false;
  }
}

/** 发一条消息；只写入，不等待回复。 */
export async function sendGrpcMessage(index) {
  const s = current();
  const stream = s.stream;
  if (!host.available || stream.state !== "open" || stream.busy) return false;

  // 模板原文用于界面回显（时间线里不该出现 secret 展开后的明文），
  // 展开后的文本才交给 sidecar。
  const authored = String(s.grpc.messages[index] ?? "").trim();
  if (!authored) {
    showToast(t("streamEmptyMessage", { index: index + 1 }), "warn");
    return false;
  }
  const resolved = resolveGrpcState(s);
  if (resolved.missing.length) {
    showMissingVariables(resolved.missing);
    return false;
  }
  const text = String(resolved.grpc.messages[index] ?? "").trim();
  let message;
  try {
    message = JSON.parse(text);
  } catch {
    showToast(t("invalidJsonMessage", { index: index + 1 }), "error");
    return false;
  }
  if (byteLength(text) > BRIDGE_BODY_LIMIT) {
    showToast(t("bodyTooLarge"), "error");
    return false;
  }

  const gen = streamGen;
  const id = stream.id;
  patchStream({ busy: "send" });
  try {
    const data = await host.invoke(
      "grpc/stream/send",
      { streamId: id, message },
      { timeoutMs: 30000 },
    );
    if (gen !== streamGen) return false;
    const outSeq = Number(data?.outSeq) || 0;
    update((st) => ({
      ...st,
      stream: {
        ...st.stream,
        busy: null,
        outSeq,
        sent: { ...st.stream.sent, [index]: outSeq },
      },
    }));
    pushTimeline([timelineEntry("out", { index: index + 1, seq: outSeq, text: authored })]);
    return true;
  } catch (error) {
    if (gen !== streamGen) return false;
    const message = errorMessage(error, t("streamSendFailed"));
    // 发送失败通常意味着流已经不可用；把本地状态标成错误，用户需要重新连接。
    update((st) => ({
      ...st,
      stream: { ...st.stream, busy: null, state: "error", error: message },
    }));
    pushTimeline([timelineEntry("error", { text: message })]);
    showToast(message, "error");
    return false;
  }
}

/**
 * 半关闭：我不再发了，但还在收。
 *
 * 客户端流靠它触发那一条总响应；双向流用它表示"说完了"，之后仍可继续收。
 */
export async function finishGrpcStream() {
  const s = current();
  const stream = s.stream;
  if (!host.available || (stream.state !== "open" && stream.state !== "halfClosed") || stream.busy) return false;
  if (stream.state === "halfClosed") return false;

  const gen = streamGen;
  const id = stream.id;
  // 点了就绪：客户端已经不可能再发消息了，界面先切到"等待回复"，
  // 不要等服务端返回才更新——那段时间正好是最需要反馈的。
  patchStream({ busy: "finish", state: "halfClosed", waitingSince: Date.now() });
  try {
    const data = await host.invoke(
      "grpc/stream/halfClose",
      { streamId: id, waitMs: s.grpc.stream.waitMs },
      { timeoutMs: Math.min(118000, s.grpc.stream.waitMs + 10000) },
    );
    if (gen !== streamGen) return false;
    applyWaitResult(data);
    update((st) => ({
      ...st,
      stream: {
        ...st.stream,
        busy: null,
        state: st.stream.state === "ended" ? "ended" : "halfClosed",
        waitingSince: st.stream.state === "ended" ? 0 : st.stream.waitingSince || Date.now(),
      },
    }));
    // 还没结束说明服务端仍在处理：继续收，直到 status 或用户终止。
    if (current().stream.state === "halfClosed") void receiveStreamLoop(gen, id);
    return true;
  } catch (error) {
    if (gen !== streamGen) return false;
    const message = errorMessage(error, t("streamFinishFailed"));
    update((st) => ({
      ...st,
      stream: { ...st.stream, busy: null, state: "error", error: message, waitingSince: 0 },
    }));
    pushTimeline([timelineEntry("error", { text: message })]);
    showToast(message, "error");
    return false;
  }
}

/** 把一次 wait / halfClose 的返回写进时间线与状态。 */
function applyWaitResult(data) {
  const entries = [];
  // 同一批消息可能既出现在 halfClose 的返回里，又出现在接收循环里，按会话内的
  // inSeq 水位去重；不能用时间线判断——时间线跨会话保留，上一条流的 seq 会误伤新会话。
  const watermark = current().stream.inSeq;
  const messages = Array.isArray(data?.messages) ? data.messages : [];
  for (const message of messages) {
    const seq = Number(message?.seq) || 0;
    if (seq <= watermark) continue;
    entries.push(timelineEntry("in", { seq, text: String(message?.json ?? "") }));
  }
  // 只记一次终态：halfClose 和接收循环都可能带回同一个 status。
  const ending = Boolean(data?.ended) && current().stream.state !== "ended";
  if (ending) {
    const status = data?.status || null;
    entries.push(timelineEntry("status", { text: streamStatusText(status), ok: (status?.code ?? 0) === 0, status }));
  }
  const patch = {
    inSeq: Number(data?.inSeq) || current().stream.inSeq,
    dropped: Number(data?.dropped) || 0,
  };
  if (data?.ended) {
    patch.state = "ended";
    patch.status = data?.status || null;
    patch.waitingSince = 0;
    // 流式调用的 header/trailer 只在终态返回一次：存进 stream 供「响应元数据」页展示。
    patch.metadata = Array.isArray(data?.metadata) ? data.metadata : [];
    patch.trailers = Array.isArray(data?.trailers) ? data.trailers : [];
  }
  update((s) => ({ ...s, stream: { ...s.stream, ...patch } }));
  pushTimeline(entries);
}

/**
 * 接收循环：单飞的 wait，超时就再挂起一次。
 *
 * 这不是定时轮询——没有消息时它挂在 sidecar 里等待，不空转也不丢帧；
 * 只是每次最多等 waitMs，避免一个请求挂太久。
 */
async function receiveStreamLoop(gen, id) {
  if (current().stream.receiving) return;
  patchStream({ receiving: true });
  try {
    while (gen === streamGen) {
      const stream = current().stream;
      if (stream.id !== id) return;
      if (stream.state !== "open" && stream.state !== "halfClosed") return;

      let data;
      try {
        data = await host.invoke(
          "grpc/stream/wait",
          { streamId: id, waitMs: current().grpc.stream.waitMs },
          { timeoutMs: Math.min(118000, current().grpc.stream.waitMs + 10000) },
        );
      } catch (error) {
        if (gen !== streamGen) return;
        const kind = describeErrorKind(error);
        const message = errorMessage(error, t("streamWaitFailed"));
        if (kind === "canceled") return;
        update((s) => ({
          ...s,
          stream: { ...s.stream, state: "error", error: message },
        }));
        pushTimeline([timelineEntry("error", { text: message })]);
        return;
      }
      if (gen !== streamGen) return;
      applyWaitResult(data);
    }
  } finally {
    if (gen === streamGen) patchStream({ receiving: false });
  }
}

/** 终止会话：取消流、关连接、回收。失败不阻塞界面。 */
export async function closeGrpcStream() {
  const s = current();
  const stream = s.stream;
  if (!stream.id) return false;

  streamGen += 1;
  const id = stream.id;
  patchStream({ busy: "close" });
  await closeStreamOnBackend("grpc", id);
  update((st) => ({
    ...st,
    stream: {
      ...createStreamState(),
      timeline: [...st.stream.timeline, { type: "note", at: st.stream.startedAt ? Date.now() - st.stream.startedAt : 0, text: t("streamClosed") }],
    },
  }));
  return true;
}

// ---------------------------------------------------------------------------
// ---------------------------------------------------------------------------
// HTTP 事件流：响应头自动识别，复用 sse/stream/wait | close
// ---------------------------------------------------------------------------
//
// 发送时不区分协议：http/send 先拿到响应头，如果是 text/event-stream 就把会话
// 交给这里，后续维持一个在飞的 wait。终止走 sse/stream/close，不复用
// request/cancel——请求已经结束，只有一个终止入口反而更清楚。

const STREAM_WAIT_MS = 20000;
/** 只有意外停止才弹 toast：正常 EOF 和用户主动终止不该再打断一次。 */
const STREAM_END_TOAST_LEVELS = { idle: "warn", expired: "warn", read_error: "error" };

function streamEventEntry(event) {
  return {
    type: "event",
    seq: Number(event?.seq) || 0,
    at: Number(event?.at) || 0,
    event: String(event?.event || "message"),
    id: String(event?.id || ""),
    retry: Number.isFinite(Number(event?.retry)) ? Number(event.retry) : -1,
    bytes: Number(event?.bytes) || 0,
    truncated: Boolean(event?.truncated),
    text: String(event?.data || ""),
  };
}

/** 把一批事件合并进时间线；结束原因单独记一条状态行，界面据此解释"为什么停了"。 */
function applyStreamBatch(batch) {
  if (!batch) return;

  const entries = Array.isArray(batch.events) ? batch.events.map(streamEventEntry) : [];
  const ended = Boolean(batch.ended);
  const reason = String(batch.reason || "");
  const limitMs = Number(batch.limitMs) || 0;
  const message = String(batch.message || "");

  update((s) => {
    const next = appendTimeline(s.stream.timeline, entries);
    const timeline = ended
      ? [
          ...next.timeline,
          {
            type: "status",
            at: relativeAt(s.stream.startedAt),
            ok: reason === "eof" || reason === "closed",
            reason,
            limitMs,
            message,
          },
        ]
      : next.timeline;
    return {
      ...s,
      stream: {
        ...s.stream,
        timeline,
        inSeq: Number(batch.inSeq) || s.stream.inSeq,
        dropped: Number(batch.dropped) || 0,
        omitted: s.stream.omitted + next.omitted,
        // 事件或结束行进来后，空态提示让位；空批次保持原样。
        ...(entries.length || ended ? { cleared: false } : {}),
        ...(ended
          ? { id: "", state: "ended", reason, limitMs, error: reason === "read_error" ? message : null }
          : {}),
      },
    };
  });

  if (ended) {
    const level = STREAM_END_TOAST_LEVELS[reason];
    if (level) showToast(sseEndText(t, reason, limitMs), level);
  }
}

/**
 * 接收循环：单飞的 wait，超时就再挂起一次。
 *
 * 与 gRPC 的循环结构一致，但结果字段不同，所以不强行合并成同一段代码。
 */
async function receiveHttpStreamLoop(gen, id) {
  if (current().stream.receiving) return;
  patchStream({ receiving: true });
  try {
    while (gen === streamGen) {
      const stream = current().stream;
      if (stream.id !== id || stream.state !== "open") return;

      let batch;
      try {
        batch = await host.invoke(
          "sse/stream/wait",
          { streamId: id, waitMs: STREAM_WAIT_MS },
          { timeoutMs: Math.min(118000, STREAM_WAIT_MS + 10000) },
        );
      } catch (error) {
        if (gen !== streamGen) return;
        if (describeErrorKind(error) === "canceled") return;
        const message = errorMessage(error, t("streamReadFailed"));
        patchStream({ state: "error", error: message });
        pushTimeline([timelineEntry("error", { text: message })]);
        showToast(message, "error");
        return;
      }

      if (gen !== streamGen) return;
      applyStreamBatch(batch);
      if (batch?.ended) return;
    }
  } finally {
    if (gen === streamGen) patchStream({ receiving: false });
  }
}

/**
 * 接手一条已经识别为事件流的响应。
 *
 * response.data 里已经带着状态码、响应头和请求回显；这里只负责把运行期状态
 * 切到时间线，并启动 wait 循环。
 */
function beginHttpStream(data) {
  const id = String(data?.stream?.streamId || "");
  if (!id) return false;

  streamGen += 1;
  const gen = streamGen;
  activeRun = null;
  cancelTimer && clearTimeout(cancelTimer);
  cancelTimer = null;

  update((s) => ({
    ...s,
    sending: false,
    discovering: false,
    canceling: false,
    response: { protocol: "http", kind: "done", data },
    // 事件流的内容就是时间线：默认停在「消息」页，响应头仍然可以点开。
    responseTab: "body",
    stream: { ...createStreamState(), kind: "sse", state: "open", id, startedAt: Date.now() },
  }));

  void receiveHttpStreamLoop(gen, id);
  return true;
}

/** 终止事件流：先让 sidecar 断开，再把本地状态收尾；响应元数据保留。 */
export async function stopHttpStream() {
  const stream = current().stream;
  if (!stream.id) return false;

  streamGen += 1;
  const id = stream.id;
  patchStream({ busy: "close", receiving: false });
  await closeStreamOnBackend("sse", id);

  update((st) => ({
    ...st,
    stream: {
      ...st.stream,
      id: "",
      busy: null,
      receiving: false,
      state: "ended",
      reason: "closed",
      timeline: [
        ...st.stream.timeline,
        { type: "status", at: relativeAt(st.stream.startedAt), ok: true, reason: "closed", limitMs: 0, message: "" },
      ],
    },
  }));
  return true;
}

// ---------------------------------------------------------------------------
// WebSocket：独立会话 + 单飞 wait
// ---------------------------------------------------------------------------
//
// 与 SSE 的最大差别在"连接就是会话"：没有响应体，连接建立后一直双向收发，
// 直到用户断开或对端关闭。所以这里自己一套状态机（多一个 closing），
// 但复用 createStreamState / appendTimeline / streamGen 与时间线渲染。

const WS_WAIT_MS = 20000;
/** 只有意外停止才弹 toast：用户主动断开和对端正常关闭不该再打断一次。 */
const WS_END_TOAST_LEVELS = { idle: "warn", expired: "warn", overflow: "warn", heartbeat: "warn", read_error: "error" };

/** 把一条 wait 返回的消息转成时间线条目。 */
function wsMessageEntry(message) {
  return {
    type: message?.dir === "out" ? "out" : "in",
    seq: Number(message?.seq) || 0,
    at: Number(message?.at) || 0,
    kind: message?.kind === "binary" ? "binary" : "text",
    bytes: Number(message?.bytes) || 0,
    text: String(message?.text ?? ""),
  };
}

/** 正常收尾：用户终止，或对端用 1000/1001 正常关闭。 */
function wsCloseOK(reason, close) {
  if (reason === "closed") return true;
  if (reason !== "peer_closed") return false;
  const code = Number(close?.code) || 0;
  return code === 1000 || code === 1001;
}

/**
 * 把一批入站消息合并进时间线，结束原因单独记一条状态行。
 *
 * 结束但队列里还有消息时后端会先把消息发完（ended=false），所以这里不用
 * 自己排空；收到 ended 时时间线里已经是完整的一批。
 */
function applyWsBatch(batch) {
  if (!batch) return;

  const entries = Array.isArray(batch.messages) ? batch.messages.map(wsMessageEntry) : [];
  const ended = Boolean(batch.ended);
  const reason = String(batch.reason || "");
  const close = batch.close || null;
  const limitMs = Number(batch.limitMs) || 0;
  const message = String(batch.message || "");

  update((s) => {
    const next = appendTimeline(s.stream.timeline, entries);
    const timeline = ended
      ? [
          ...next.timeline,
          {
            type: "status",
            at: relativeAt(s.stream.startedAt),
            ok: wsCloseOK(reason, close),
            reason,
            close,
            limitMs,
            message,
          },
        ]
      : next.timeline;
    return {
      ...s,
      stream: {
        ...s.stream,
        timeline,
        inSeq: Number(batch.inSeq) || s.stream.inSeq,
        outSeq: Number(batch.outSeq) || s.stream.outSeq,
        dropped: Number(batch.dropped) || 0,
        omitted: s.stream.omitted + next.omitted,
        // 消息或结束行进来后，空态提示让位；空批次保持原样。
        ...(entries.length || ended ? { cleared: false } : {}),
        ...(ended
          ? { id: "", state: "ended", reason, close, limitMs, error: reason === "read_error" ? message : null }
          : {}),
      },
    };
  });

  if (ended) {
    const level = WS_END_TOAST_LEVELS[reason];
    if (level && !wsCloseOK(reason, close)) {
      showToast(message || wsEndText(t, reason, close, limitMs), level);
    }
  }
}

/**
 * 接收循环：单飞的 ws/wait，超时就再挂起一次。
 *
 * 与 SSE 的结构一致：没有消息时它挂在 sidecar 里等待，不空转也不丢帧。
 */
async function receiveWsLoop(gen, id) {
  if (current().stream.receiving) return;
  patchStream({ receiving: true });
  try {
    while (gen === streamGen) {
      const stream = current().stream;
      if (stream.id !== id) return;
      if (stream.state !== "open" && stream.state !== "closing") return;

      let batch;
      try {
        batch = await host.invoke(
          "ws/wait",
          { streamId: id, waitMs: WS_WAIT_MS },
          { timeoutMs: Math.min(118000, WS_WAIT_MS + 10000) },
        );
      } catch (error) {
        if (gen !== streamGen) return;
        if (describeErrorKind(error) === "canceled") return;
        const message = errorMessage(error, t("streamReadFailed"));
        patchStream({ state: "error", error: message });
        pushTimeline([timelineEntry("error", { text: message })]);
        showToast(message, "error");
        return;
      }

      if (gen !== streamGen) return;
      applyWsBatch(batch);
      if (batch?.ended) return;
    }
  } finally {
    if (gen === streamGen) patchStream({ receiving: false });
  }
}

/**
 * 建立 WebSocket 连接。
 *
 * 复用 beginRun：握手阶段同样可以终止（request/cancel 会 cancel 握手 context），
 * 按钮与加载态的语义和 HTTP / gRPC 完全一致，用户不需要学第二套。
 */
export async function connectWs() {
  const s = current();
  if (s.sending || s.discovering || !host.available) return false;

  const resolved = resolveWsTemplates(s.ws, s.variables);
  if (resolved.missing.length) {
    showMissingVariables(resolved.missing);
    return false;
  }
  const ws = resolved.ws;
  const url = String(ws.url || "").trim();
  if (!url) {
    showToast(t("needWsUrl"), "warn");
    return false;
  }
  try {
    const parsed = new URL(url);
    if (parsed.protocol !== "ws:" && parsed.protocol !== "wss:") {
      showToast(t("wsUrlScheme"), "error");
      return false;
    }
  } catch {
    showToast(t("wsUrlInvalid"), "error");
    return false;
  }

  // 旧会话必须显式关闭，否则 sidecar 里会留着一条没人用的连接。
  const previous = current().stream;
  if (previous.id) await closeStreamOnBackend("ws", previous.id);

  streamGen += 1;
  const gen = streamGen;

  const headers = enabledEntries(ws.headers);
  const subprotocols = normalizeSubprotocols(ws.subprotocols);
  const timeoutMs = clampNumber(ws.timeoutMs, WS_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX);
  const payload = toSnapshot(current());

  update((st) => ({
    ...st,
    stream: {
      ...createStreamState(),
      kind: "ws",
      state: "connecting",
      startedAt: Date.now(),
      timeline: st.stream.timeline.length
        ? [...st.stream.timeline, { type: "note", at: 0, text: t("streamNewSession") }]
        : st.stream.timeline,
    },
  }));

  const run = beginRun("ws", "send");
  const started = performance.now();
  try {
    const data = await host.invoke(
      "ws/open",
      {
        url,
        headers,
        subprotocols,
        timeoutMs,
        skipTlsVerify: Boolean(ws.skipTlsVerify),
        idleTimeoutMs: STREAM_IDLE_DEFAULT,
        maxDurationMs: STREAM_DURATION_DEFAULT,
        requestId: run.id,
      },
      { timeoutMs: Math.min(118000, timeoutMs + 5000) },
    );
    const id = String(data?.streamId || "");
    if (gen !== streamGen) {
      // 握手成功但用户已经切走：这条连接没人认领，必须自己关掉。
      void closeStreamOnBackend("ws", id);
      return false;
    }
    if (!id) throw new Error(t("wsOpenFailed"));

    finishRun(run, {
      protocol: "ws",
      kind: "done",
      data,
      elapsedMs: Math.round(performance.now() - started),
    });
    update((st) => ({
      ...st,
      stream: { ...st.stream, id, kind: "ws", state: "open", handshake: data, error: null },
    }));
    void receiveWsLoop(gen, id);
    return true;
  } catch (error) {
    const message = errorMessage(error, t("wsOpenFailed"));
    if (gen === streamGen) {
      finishRun(run, {
        protocol: "ws",
        kind: "error",
        error: message,
        errorKind: describeErrorKind(error),
        // 握手失败的 details（status / headers / bodyPreview）要带到界面，
        // 否则用户只知道"被拒绝了"，不知道被谁、以什么理由拒绝。
        errorDetails: error?.data && typeof error.data === "object" ? error.data : null,
        elapsedMs: Math.round(performance.now() - started),
      });
    }
    // 握手失败或被新的上下文接管：kind 留在空串，让响应面板显示错误详情
    // 而不是一条空时间线；本地状态只在本轮仍然有效时写。
    if (gen !== streamGen) return false;
    update((st) => ({ ...st, stream: { ...st.stream, kind: "", state: "error", error: message } }));
    showToast(message, "error");
    return false;
  } finally {
    // 无论成功、失败还是握手期间切走，都要收尾这次 run：否则界面会一直停在
    // "连接中"，终止按钮也失去目标（beginRun 已经把 sending 置为 true）。
    if (isCurrentRun(run)) {
      finishRun(run, {
        protocol: "ws",
        kind: "error",
        errorKind: "canceled",
        error: t("requestCanceled"),
      });
    }
    await addHistory(payload);
    scheduleDraftPersist();
  }
}

/** 发一条文本消息；只写入，不等回复。 */
export async function sendWsMessage() {
  const s = current();
  const stream = s.stream;
  if (!host.available || stream.state !== "open" || stream.busy) return false;

  const authored = String(s.ws.messageText ?? "");
  if (!authored.trim()) {
    showToast(t("wsEmptyMessage"), "warn");
    return false;
  }
  const resolved = resolveWsTemplates(s.ws, s.variables);
  if (resolved.missing.length) {
    showMissingVariables(resolved.missing);
    return false;
  }
  const text = String(resolved.ws.messageText ?? "");
  if (byteLength(text) > WS_MESSAGE_LIMIT) {
    showToast(t("wsMessageTooLarge", { limit: formatBytes(WS_MESSAGE_LIMIT) }), "error");
    return false;
  }

  const gen = streamGen;
  const id = stream.id;
  patchStream({ busy: "send" });

  // 本地先回显：等 sidecar 回显才显示会有肉眼可见的延迟。序号先用 0 占位，
  // RPC 返回后用 outSeq 补上，两边顺序由此对齐。
  const entry = {
    type: "out",
    seq: 0,
    at: relativeAt(stream.startedAt),
    kind: "text",
    bytes: byteLength(text),
    text: authored,
    pending: true,
  };
  pushTimeline([entry]);

  try {
    const data = await host.invoke("ws/send", { streamId: id, kind: "text", text }, { timeoutMs: 15000 });
    if (gen !== streamGen) return false;
    const outSeq = Number(data?.outSeq) || 0;
    update((st) => ({
      ...st,
      stream: {
        ...st.stream,
        busy: null,
        outSeq,
        timeline: st.stream.timeline.map((item) => (item === entry ? { ...item, seq: outSeq, pending: false } : item)),
      },
    }));
    return true;
  } catch (error) {
    if (gen !== streamGen) return false;
    const message = errorMessage(error, t("wsSendFailed"));
    // 发送失败通常意味着连接已经不可用；这里只回滚本地回显，
    // 终态由接收循环按真实原因（读错误/对端关闭）给出。
    update((st) => ({
      ...st,
      stream: { ...st.stream, busy: null, timeline: st.stream.timeline.filter((item) => item !== entry) },
    }));
    pushTimeline([timelineEntry("error", { text: message })]);
    showToast(message, "error");
    return false;
  }
}

/** 终止 WebSocket 会话：发关闭帧、等对端回声、回收。 */
export async function closeWs() {
  const stream = current().stream;
  if (!stream.id) return false;

  streamGen += 1;
  const id = stream.id;
  patchStream({ busy: "close", state: "closing", receiving: false });
  await closeStreamOnBackend("ws", id);

  update((st) => {
    const close = st.stream.close || { code: 1000, reason: "", clean: true };
    return {
      ...st,
      stream: {
        ...st.stream,
        id: "",
        busy: null,
        receiving: false,
        state: "ended",
        reason: "closed",
        close,
        timeline: [
          ...st.stream.timeline,
          {
            type: "status",
            at: relativeAt(st.stream.startedAt),
            ok: true,
            reason: "closed",
            close,
            limitMs: 0,
            message: "",
          },
        ],
      },
    };
  });
  return true;
}

/**
 * 重连 WS：先关掉当前连接再连到地址栏里的新地址。
 *
 * 地址栏回车走这里而不是 `closeWs()`：已连接时用户改完地址按回车，预期是连到新地址，
 * 断开有独立按钮。`closeWs` 会等对端 echo（后端最多 3 秒），所以必须 await 之后再连，
 * 否则两条连接会同时占着并发名额。
 */
export async function reconnectWs() {
  if (current().stream.id) await closeWs();
  return connectWs();
}

/**
 * 页面即将销毁时的最佳努力清理。
 *
 * 关闭标签页 / 刷新时，前端没有可靠的卸载回调：页面一销毁，后续调用就发不出去。
 * 不清理的话，sidecar 里的会话要等空闲 TTL（3 分钟）才回收，期间：
 *  - 服务端仍认为订阅有效；
 *  - 消息继续入队并在满后丢弃；
 *  - 连续开关标签页会撞上“最多 4 条会话”的上限。
 *
 * 这里只做优化，不承担正确性：请求可能根本到不了（桥是 postMessage，页面可能先被销毁），
 * 失败一律忽略，正确性仍由 sidecar 的 TTL 兜底。
 */
function flushStreamOnUnload() {
  const stream = current().stream;
  const id = stream.id;
  if (!id || !host.available) return;
  const method = streamCloseMethod(stream.kind);
  if (!method) return;
  try {
    // 不 await：页面正在销毁，拿不到结果，也没有需要恢复的状态。
    void host.invoke(method, { streamId: id }, { timeoutMs: 2000 });
  } catch {
    // 宿主已不可用，交给 TTL。
  }
}

/**
 * 页面即将销毁时尽力关掉正在进行的下载。
 *
 * 和流会话同理：不清理的话 sidecar 会一直攥着响应体直到空闲 TTL（2 分钟），
 * 期间连接和内存都白占着。这里同样不 await、失败忽略，正确性靠 TTL 兜底。
 */
function flushDownloadOnUnload() {
  const run = activeDownload;
  if (!run || !host.available) return;
  try {
    void host.invoke("http/download/cancel", { downloadId: run.id }, { timeoutMs: 2000 });
  } catch {
    // 宿主已不可用，交给 TTL。
  }
}

let unloadCleanupInstalled = false;

/**
 * 注册 pagehide 清理，返回注销函数（给 onMount 用）。
 *
 * 用 pagehide 而不是 beforeunload：后者在移动端与 bfcache 场景不可靠。
 * bfcache 把页面“冻结”时也会触发 pagehide（persisted = true），那种情况页面之后可能
 * 原样恢复，不算离开，不能关会话。
 */
export function installStreamUnloadCleanup() {
  if (unloadCleanupInstalled || typeof window === "undefined") return () => {};
  unloadCleanupInstalled = true;

  const onPageHide = (event) => {
    if (event?.persisted) return;
    flushStreamOnUnload();
    flushDownloadOnUnload();
  };
  window.addEventListener("pagehide", onPageHide);

  return () => {
    window.removeEventListener("pagehide", onPageHide);
    unloadCleanupInstalled = false;
  };
}

/** 打开历史的「选项」时展示的取值；超出范围按边界收敛。 */
export function normalizeStreamSettings(value) {
  return {
    waitMs: clampNumber(value?.waitMs, STREAM_WAIT_DEFAULT, STREAM_WAIT_MIN, STREAM_WAIT_MAX),
    idleTimeoutMs: clampNumber(value?.idleTimeoutMs, STREAM_IDLE_DEFAULT, STREAM_IDLE_MIN, STREAM_IDLE_MAX),
    maxDurationMs: clampNumber(value?.maxDurationMs, STREAM_DURATION_DEFAULT, STREAM_DURATION_MIN, STREAM_DURATION_MAX),
  };
}

export async function copyResponse() {
  const text = responseText(current().response);
  if (!text) {
    showToast(t("nothingToCopy"), "warn");
    return;
  }
  try {
    await host.copy(text);
    showToast(t("copyDone"), "ok");
  } catch {
    showToast(t("copyFailed"), "error");
  }
}
