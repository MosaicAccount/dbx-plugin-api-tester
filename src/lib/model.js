/**
 * 领域常量与纯函数。
 *
 * 这里不碰 DOM、不碰宿主，只做数据归一化和计算，因此可以被单元测试直接覆盖。
 */

export const HTTP_TIMEOUT_DEFAULT = 30000;
export const GRPC_TIMEOUT_DEFAULT = 20000;
export const TIMEOUT_MAX = 110000;
export const HISTORY_LIMIT = 30;
export const DRAFT_LIMIT = 200000;
export const SAVE_LIMIT = 240000;
export const BRIDGE_BODY_LIMIT = 1800000;
export const NEW_FOLDER = "__new__";

/**
 * 集合导入 / 导出的限制，必须与 sidecar 的 internal/collection 保持一致。
 *
 * 前端提前检查文件大小只是为了不在超大文件上白花一次读取与解析；
 * 条数与层级的硬判定仍在后端，两处数值要一起改。
 */
export const COLLECTION_FILE_LIMIT = 2 * 1024 * 1024;
export const COLLECTION_REQUEST_LIMIT = 1000;
export const COLLECTION_FOLDER_DEPTH_LIMIT = 16;
/**
 * 一次导入允许写进宿主存储的总字节数。
 *
 * 宿主存储整库约 1 MiB，历史记录与已有请求都在里面；导入是批量写入，
 * 不在写之前收敛总量的话，最后几条会以"保存失败"的形式零散地暴露出来。
 */
export const IMPORT_TOTAL_LIMIT = 600 * 1024;

/**
 * 导入 proto 文件的限制。
 *
 * 文件内容会随请求快照一起写进宿主存储（单值上限 256 KiB），所以前端比后端更早
 * 收紧总量：留出消息、metadata 等字段的空间，避免"能导入但保存失败"。
 */
export const PROTO_FILE_LIMIT = 128 * 1024;
export const PROTO_TOTAL_LIMIT = 160 * 1024;
export const PROTO_FILE_COUNT_LIMIT = 64;

/**
 * multipart 上传的限制。
 *
 * 文件不再塞进单个 JSON-RPC 消息：按 MULTIPART_UPLOAD_CHUNK 分块交给 sidecar
 * 暂存到临时文件，发送时流式拼成正文。因此上限只是"别把用户磁盘写满"的保守值，
 * 不是技术上限，与 BRIDGE_BODY_LIMIT 无关。后端 internal/uploads 与 httptool
 * 里有同样的值；要支持更大的单文件，改这三处常量即可。
 */
export const MULTIPART_FILE_LIMIT = 1 * 1024 * 1024 * 1024;
export const MULTIPART_TOTAL_LIMIT = 5 * 1024 * 1024 * 1024;
export const MULTIPART_FILE_COUNT_LIMIT = 100;
export const MULTIPART_UPLOAD_CHUNK = 512 * 1024;
/** 文件行字段名留空时使用的默认 part 名（绝不拿文件名顶替用户填的字段名）。 */
export const MULTIPART_DEFAULT_PART_NAME = "file";

/**
 * 交互式会话（客户端流 / 双向流）的时限。
 *
 * 默认值与后端 stream_session.go 保持一致；后端还会再校验一次，
 * 前端先收敛是为了让用户在失焦时就看到合法值，而不是点了发送才报错。
 */
export const STREAM_WAIT_DEFAULT = 20000;
export const STREAM_WAIT_MIN = 5000;
export const STREAM_WAIT_MAX = 60000;
export const STREAM_IDLE_DEFAULT = 180000;
export const STREAM_IDLE_MIN = 30000;
export const STREAM_IDLE_MAX = 900000;
export const STREAM_DURATION_DEFAULT = 1800000;
export const STREAM_DURATION_MIN = 60000;
export const STREAM_DURATION_MAX = 7200000;

/**
 * WebSocket 的限额，必须与 backend/internal/wstool 保持一致。
 *
 * 握手超时沿用 HTTP 的默认值与上限（同一处输入不该按协议给出两个数）；
 * 单条消息 1 MB 是 v1 的既定边界：超过就由 sidecar 以 1009 结束会话。
 */
export const WS_TIMEOUT_DEFAULT = 30000;
export const WS_MESSAGE_LIMIT = 1024 * 1024;
/** 子协议候选的数量上限；再多只是把握手头写长，没有实际意义。 */
export const WS_SUBPROTOCOL_LIMIT = 16;

/**
 * 把响应体流式保存到本地文件时的限额。
 *
 * 大小未知，所以走"边收边写"：每次从 sidecar 读一块、写一块，内存里只留一块。
 * 读块大小以宿主 beginSave 返回的 chunkBytes 为准，缺省用 DOWNLOAD_CHUNK_DEFAULT。
 */
export const DOWNLOAD_CHUNK_DEFAULT = 256 * 1024;
/** 单次 read 的等待上限；到点没有新数据后端会作废会话并返回 timeout。 */
export const DOWNLOAD_READ_TIMEOUT_MS = 30000;
/** 宿主没给出文件名时保存对话框用的兜底名。 */
export const DOWNLOAD_FALLBACK_NAME = "download.bin";

export const IS_MAC =
  typeof navigator === "undefined" ? false : /Mac|iPhone|iPad|iPod/.test(navigator.platform || navigator.userAgent || "");
export const SAVE_SHORTCUT = IS_MAC ? "⌘S" : "Ctrl+S";
export const SAVE_AS_SHORTCUT = IS_MAC ? "⇧⌘S" : "Ctrl+Shift+S";

/**
 * 请求体类型注册表：类型、下拉文案、编辑器种类、默认 Content-Type、能否自定义
 * 都只有这一份定义。
 *
 * 以前这四件事分散在类型数组、Content-Type 映射、面板 if/else、序列化分支里，
 * 加类型时漏掉任何一处就会出现「下拉有选项、界面没变化」——#11 就是这么来的。
 * 新类型只需在数组里加一项，下拉、编辑器、Content-Type、序列化都会跟着走。
 *
 * editor 的取值决定用哪个编辑器与哪种序列化：
 * - `none`     不发送正文
 * - `raw`      JSON / 文本 / XML 共用的代码编辑器，正文来自 bodyText
 * - `kv`       键值行编辑器，按 application/x-www-form-urlencoded 编码
 * - `multipart` 文本字段 + 文件行，boundary 与 Content-Type 由 sidecar 生成
 */
export const BODY_TYPES = [
  {
    id: "form",
    labelKey: "form",
    group: "bodyGroupForm",
    icon: "M2.5 2.4h7v7.2h-7zM4.5 5h3M4.5 7h2",
    editor: "kv",
    contentType: "application/x-www-form-urlencoded",
  },
  {
    id: "multipart",
    labelKey: "multipart",
    group: "bodyGroupForm",
    icon: "M2.5 2.4h7v7.2h-7zM4.5 5h3M4.5 7h2",
    editor: "multipart",
    // boundary 必须由 sidecar 生成，界面不给自定义入口。
    contentType: "",
    generated: true,
  },
  {
    id: "json",
    label: "JSON",
    group: "bodyGroupRaw",
    icon: "M4.6 3.2 2.2 6l2.4 2.8M7.4 3.2 9.8 6 7.4 8.8",
    editor: "raw",
    contentType: "application/json",
  },
  {
    id: "text",
    labelKey: "text",
    group: "bodyGroupRaw",
    icon: "M4.6 3.2 2.2 6l2.4 2.8M7.4 3.2 9.8 6 7.4 8.8",
    editor: "raw",
    // 不带 charset 时部分服务端按 US-ASCII 解释，中文会乱码；JSON 规范默认 UTF-8，
    // 不加 charset 才是主流写法，所以只有纯文本类型显式声明。
    contentType: "text/plain; charset=utf-8",
  },
  {
    id: "xml",
    label: "XML",
    group: "bodyGroupRaw",
    icon: "M4.6 3.2 2.2 6l2.4 2.8M7.4 3.2 9.8 6 7.4 8.8",
    editor: "raw",
    contentType: "application/xml",
  },
  {
    id: "none",
    labelKey: "bodyNone",
    group: "bodyGroupOther",
    icon: "M2.8 2.8h2.2v2.2h-2.2zM7 2.8h2.2v2.2h-2.2zM2.8 7h2.2v2.2h-2.2zM7 7h2.2v2.2h-2.2z",
    editor: "none",
    contentType: "",
  },
];

/** 合法类型 id，按注册表顺序（也是下拉顺序）。 */
export const BODY_TYPE_IDS = BODY_TYPES.map((type) => type.id);

/** 取类型定义；未知值统一回退到「不发送正文」，调用方不必各自兜底。 */
export function bodyTypeSpec(id) {
  return BODY_TYPES.find((type) => type.id === id) || BODY_TYPES[BODY_TYPES.length - 1];
}

/** 把任意输入收敛成合法类型 id。 */
export function normalizeBodyType(id) {
  return BODY_TYPE_IDS.includes(id) ? id : "none";
}
/**
 * 方法下拉里的常用动词。
 *
 * TRACE / CONNECT 也放进来：后端接受任意合法 token，界面却只列 7 种时，
 * 这两种标准方法就永远没法新建。更冷门的方法用下拉里的「自定义方法」入口。
 */
export const HTTP_METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "TRACE", "CONNECT"];
export const PROTOCOLS = ["http", "grpc", "ws"];

/** @returns {{ name: string, value: string, enabled: boolean }} */
export function blankKV() {
  return { name: "", value: "", enabled: true };
}

export function defaultHttp(settings) {
  return {
    method: "GET",
    url: "",
    params: [blankKV()],
    headers: [blankKV()],
    bodyType: "none",
    bodyText: "",
    // 表单行由 Form 与 Multipart Form 共用：文本行发普通字段，文件行可以挂
    // 多个文件（同一个字段名生成多个 part）。文件内容暂存在 sidecar，快照只带
    // 文件名 / 类型 / 大小，重新打开后需要重新选择。
    formRows: [],
    timeoutMs: clampNumber(settings?.httpTimeoutMs, HTTP_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX),
    followRedirects: true,
    skipTlsVerify: false,
  };
}

export function defaultGrpc(settings) {
  return {
    target: "",
    tls: false,
    skipTlsVerify: false,
    // reflection：从服务端反射发现方法；file：用导入的 .proto 文件解析（适合未开反射的服务）。
    schemaMode: "reflection",
    protoFiles: [],
    service: "",
    method: "",
    metadata: [blankKV()],
    // 消息用数组：一元与服务端流只用第一条，客户端流/双向流可以有多条。
    // 统一成数组后，切换方法类型不需要重排请求体。
    // 空白保持空字符串，让编辑器显示"输入 JSON 消息"的占位提示，而不是看起来像真实内容的 {}。
    messages: [""],
    timeoutMs: clampNumber(settings?.grpcTimeoutMs, GRPC_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX),
    // 交互式会话（客户端流 / 双向流）的时限；一元与服务端流不使用。
    stream: defaultStreamOptions(),
    services: [],
    methods: [],
  };
}

/**
 * WebSocket 请求的默认配置。
 *
 * 与 http / grpc 平级、独立成块：WS 没有 method/body，URL 是 ws:// 或 wss://，
 * 把它塞进 HTTP 表单只会让两边的语义都变模糊（见 docs/WebSocket 支持设计.md）。
 */
export function defaultWs(settings) {
  return {
    url: "",
    // 握手头与子协议是两件事：子协议必须走独立字段，不能用头重复设置。
    headers: [blankKV()],
    subprotocols: [],
    // 消息编辑器的内容随请求保存：重开草稿后还能直接再发一次。
    messageText: "",
    timeoutMs: clampNumber(settings?.httpTimeoutMs, WS_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX),
    skipTlsVerify: false,
  };
}

/**
 * 把用户输入的一串子协议收敛成合法数组。
 *
 * 界面用一个逗号分隔的输入框收集候选（比再做一个键值编辑器省一层交互），
 * 这里负责切分、去重、丢空项；非法 token 留给后端报 -32602，
 * 前端不再重复实现一遍 RFC 7230 的 token 规则。
 */
export function normalizeSubprotocols(value) {
  // 逗号可能是全角：中文输入法下用户很容易打出「，」，它同样是分隔符而不是内容。
  const list = Array.isArray(value) ? value : String(value ?? "").split(/[\s,，]+/);
  const result = [];
  for (const item of list) {
    const name = String(item ?? "").trim();
    if (!name || result.includes(name)) continue;
    if (result.length >= WS_SUBPROTOCOL_LIMIT) break;
    result.push(name);
  }
  return result;
}

/** 子协议数组 → 输入框里的展示文本。 */
export function subprotocolsText(value) {
  return normalizeSubprotocols(value).join(", ");
}

/** 交互式会话的时限选项，随请求快照一起保存。 */
export function defaultStreamOptions() {
  return {
    waitMs: STREAM_WAIT_DEFAULT,
    idleTimeoutMs: STREAM_IDLE_DEFAULT,
    maxDurationMs: STREAM_DURATION_DEFAULT,
  };
}

/** 归一化会话时限；缺失或非法值回落到默认，超出范围按边界收敛。 */
export function normalizeStreamOptions(value) {
  const options = value && typeof value === "object" ? value : {};
  return {
    waitMs: clampNumber(options.waitMs, STREAM_WAIT_DEFAULT, STREAM_WAIT_MIN, STREAM_WAIT_MAX),
    idleTimeoutMs: clampNumber(options.idleTimeoutMs, STREAM_IDLE_DEFAULT, STREAM_IDLE_MIN, STREAM_IDLE_MAX),
    maxDurationMs: clampNumber(options.maxDurationMs, STREAM_DURATION_DEFAULT, STREAM_DURATION_MIN, STREAM_DURATION_MAX),
  };
}

/** 默认超时偏好：新建请求使用它，单个请求仍可在「选项」里覆盖。 */
export function defaultSettings() {
  return { httpTimeoutMs: HTTP_TIMEOUT_DEFAULT, grpcTimeoutMs: GRPC_TIMEOUT_DEFAULT };
}

/** 归一化持久化的超时设置；缺失或非法值回落到内置默认。 */
export function normalizeSettings(value) {
  const settings = value && typeof value === "object" ? value : {};
  return {
    httpTimeoutMs: clampNumber(settings.httpTimeoutMs, HTTP_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX),
    grpcTimeoutMs: clampNumber(settings.grpcTimeoutMs, GRPC_TIMEOUT_DEFAULT, 1, TIMEOUT_MAX),
  };
}

export function clampNumber(value, fallback, minimum, maximum) {
  const parsed = Number(value);
  if (!Number.isFinite(parsed) || parsed <= 0) return fallback;
  return Math.max(minimum, Math.min(maximum, Math.round(parsed)));
}

export function normalizeKV(value) {
  if (!Array.isArray(value)) return [blankKV()];
  const rows = value
    .filter((item) => item && typeof item === "object")
    .map((item) => ({
      name: item.name === undefined || item.name === null ? "" : String(item.name),
      value: item.value === undefined || item.value === null ? "" : String(item.value),
      enabled: item.enabled !== false,
    }));
  return rows.length ? rows : [blankKV()];
}

/**
 * 这个 Enter 是否只是输入法在确认上屏。
 *
 * 输入法（拼音、五笔、日文等）用 Enter 确认候选词时会先触发一次 keydown，这类事件带
 * `isComposing`，部分浏览器只在 `keyCode` 上留 229。它属于文本输入的一部分，不能被
 * 当成"确认 / 发送 / 新增一行"这类命令：一旦顺着它执行命令并挪动焦点，输入法稍后到达
 * 的上屏文本就会落进新的焦点，用户看到的就是"刚输入的内容跳走了"。
 *
 * @param {{ key?: string, isComposing?: boolean, keyCode?: number } | null | undefined} event
 */
export function isComposingEnter(event) {
  if (!event || event.key !== "Enter") return false;
  return Boolean(event.isComposing || event.keyCode === 229);
}

/**
 * 键值行 / 表单行里按下的 Enter 是否应该追加一行。
 *
 * 只有最后一行的 Enter 才追加，让用户在末尾连续录入下一项；输入法确认上屏的那次
 * Enter 不算（见 isComposingEnter）。
 *
 * @param {{ key?: string, isComposing?: boolean, keyCode?: number } | null | undefined} event
 * @param {number} index 触发按键的行下标
 * @param {number} length 当前行数
 */
export function shouldAppendRowOnEnter(event, index, length) {
  if (!event || event.key !== "Enter" || isComposingEnter(event)) return false;
  return index === length - 1;
}

/**
 * WS 地址栏按 Enter 时该做什么。
 *
 * 地址栏是 WS 的唯一入口，回车是"连到这个地址"的自然表达：已连接时改完地址再回车，
 * 预期是连到新地址，而不是把当前连接断掉（断开有独立按钮）。所以已连接时返回
 * `reconnect`，由调用方先关后连；连接中 / 正在关闭时什么都不做，避免重复提交。
 *
 * @param {{ state?: string } | null | undefined} stream
 * @returns {"connect" | "reconnect" | "none"}
 */
export function wsEnterAction(stream) {
  const state = stream?.state || "idle";
  if (state === "connecting" || state === "closing") return "none";
  if (state === "open" || state === "halfClosed") return "reconnect";
  return "connect";
}

// ---------------------------------------------------------------------------
// 变量与环境
// ---------------------------------------------------------------------------
//
// 变量只在发送前展开一次，草稿 / 历史 / 已保存请求里保留 `{{name}}` 原文：
// 换一个环境重放同一条请求才有意义。secret 只做界面掩码与导出跳过，宿主存储
// 本身是明文键值（见 #7 的「待确认」）。

/** 单个环境下变量的条数上限。 */
export const VARIABLE_COUNT_LIMIT = 200;
/** 单个变量值的字节上限（按 UTF-8 计）。 */
export const VARIABLE_VALUE_LIMIT = 16 * 1024;
/**
 * 变量集整体的字节预算。
 *
 * 变量集写在一个宿主键里，宿主单值上限约 256 KiB；给草稿、索引、历史留出空间后
 * 按 200 KiB 收敛。200 条 × 16 KiB 远超这个预算，所以必须在写入前检查：否则
 * 界面显示"已保存"、重载后变量却少了一半。
 */
export const VARIABLES_BYTE_LIMIT = 200 * 1024;
/** 合法变量名：字母数字与 `_ . -`，首尾空白在比较时忽略。 */
export const VARIABLE_NAME_PATTERN = /^[A-Za-z0-9_.-]+$/;
/**
 * `{{name}}` 标记。
 *
 * 内容不跨大括号，所以 JSON 正文里的嵌套结构不会被误当成变量；没有闭合的
 * `{{` 也保持原文，不会把一个写了一半的模板吃掉。
 */
const VARIABLE_TOKEN = /\{\{([^{}]*)\}\}/g;

/** 空变量集；旧数据加载后就用它，不报错。 */
export function defaultVariables() {
  return { globals: [], environments: [], activeEnvironmentId: "" };
}

/** @returns {{ name: string, value: string, enabled: boolean, secret: boolean }} */
export function blankVariable() {
  return { name: "", value: "", enabled: true, secret: false };
}

/**
 * 归一化单批变量行。
 *
 * 默认丢掉既没有名字也没有值的空行（加载旧数据时清理存储）；`keepBlank` 用于
 * 编辑期写入——用户刚点「新增变量」得到的就是一行空白，不能立刻又被归一化掉。
 */
export function normalizeVariableRows(value, options = {}) {
  if (!Array.isArray(value)) return [];
  const keepBlank = options.keepBlank === true;
  const rows = [];
  for (const item of value) {
    if (!item || typeof item !== "object") continue;
    const name = item.name === undefined || item.name === null ? "" : String(item.name);
    const text = item.value === undefined || item.value === null ? "" : String(item.value);
    if (!keepBlank && !name.trim() && !text) continue;
    rows.push({ name, value: text, enabled: item.enabled !== false, secret: item.secret === true });
  }
  return rows;
}

/**
 * 归一化持久化的变量集合。
 *
 * 空环境名给一个占位名而不是丢弃：用户刚点了「新增环境」就去编辑变量时，
 * 环境不该因为名字还空着而消失。activeEnvironmentId 指向不存在的环境时清空，
 * 否则界面会显示一个选不中的环境。
 */
export function normalizeVariables(value, options = {}) {
  const source = value && typeof value === "object" ? value : {};
  const environments = [];
  const seenIds = new Set();
  for (const item of Array.isArray(source.environments) ? source.environments : []) {
    if (!item || typeof item !== "object") continue;
    let id = typeof item.id === "string" && item.id ? item.id : uid();
    if (seenIds.has(id)) id = uid();
    seenIds.add(id);
    const name = String(item.name || "").trim() || `Environment ${environments.length + 1}`;
    environments.push({ id, name, variables: normalizeVariableRows(item.variables, options) });
  }
  const active = typeof source.activeEnvironmentId === "string" ? source.activeEnvironmentId : "";
  return {
    globals: normalizeVariableRows(source.globals, options),
    environments,
    activeEnvironmentId: environments.some((env) => env.id === active) ? active : "",
  };
}

/** 当前环境（没有选中时返回 null）。 */
export function activeEnvironment(variables) {
  const id = variables?.activeEnvironmentId;
  if (!id) return null;
  return (variables?.environments || []).find((env) => env.id === id) || null;
}

/**
 * 展开用的变量表：全局在前、当前环境在后，后者覆盖同名的前者。
 *
 * 只收启用且名字合法的行：非法名在编辑器里已经报错，这里跳过它就等于
 * "这条变量不会被 {{...}} 引用"，不会让一次发送因为一个写错的变量名而失败。
 */
export function activeVariables(variables) {
  const map = new Map();
  const add = (rows) => {
    for (const row of Array.isArray(rows) ? rows : []) {
      if (!row || row.enabled === false) continue;
      const name = String(row.name || "").trim();
      if (!name || !VARIABLE_NAME_PATTERN.test(name)) continue;
      map.set(name, row.value === undefined || row.value === null ? "" : String(row.value));
    }
  };
  add(variables?.globals);
  add(activeEnvironment(variables)?.variables);
  return map;
}

/** 把一处文本里的 `{{name}}` 展开一次；返回展开结果与缺失的变量名。 */
export function resolveTemplate(text, variables) {
  const map = variables instanceof Map ? variables : activeVariables(variables);
  const source = typeof text === "string" ? text : text === undefined || text === null ? "" : String(text);
  const missing = [];
  const output = source.replace(VARIABLE_TOKEN, (whole, rawName) => {
    const name = String(rawName).trim();
    // 非法名不是变量引用（例如 JSON 里的 `{{ }}` 模板片段），原样保留。
    if (!name || !VARIABLE_NAME_PATTERN.test(name)) return whole;
    if (map.has(name)) return map.get(name);
    if (!missing.includes(name)) missing.push(name);
    return whole;
  });
  return { text: output, missing };
}

/**
 * 把一段文本切成「普通文字 / 已定义变量 / 缺失变量」片段，供输入框上色。
 *
 * 与 `resolveTemplate` 共用同一套标记与变量名规则：片段里的 text 拼起来必须
 * 和原文完全一致（高亮层靠它对齐输入框里的文字），所以非法或空标记原样留在
 * 普通片段里，不做替换。
 *
 * @returns {{ text: string, name?: string, state?: "defined" | "missing" }[]}
 */
export function tokenizeTemplate(text, variables) {
  const map = variables instanceof Map ? variables : activeVariables(variables);
  const source = String(text ?? "");
  /** @type {{ text: string, name?: string, state?: "defined" | "missing" }[]} */
  const segments = [];
  let last = 0;
  // 每次用新的正则：VARIABLE_TOKEN 是共享的全局正则，直接 matchAll 会被
  // 上一次使用的 lastIndex 影响。
  for (const match of source.matchAll(/\{\{([^{}]*)\}\}/g)) {
    const name = String(match[1] || "").trim();
    if (!name || !VARIABLE_NAME_PATTERN.test(name)) continue;
    const start = match.index ?? 0;
    if (start > last) segments.push({ text: source.slice(last, start) });
    segments.push({ text: match[0], name, state: map.has(name) ? "defined" : "missing" });
    last = start + match[0].length;
  }
  if (last < source.length) segments.push({ text: source.slice(last) });
  return segments;
}

/** 汇总多处展开结果里的缺失变量，保持首次出现的顺序。 */
function collectMissing(missing, result) {
  for (const name of result.missing) if (!missing.includes(name)) missing.push(name);
}

/** 展开 HTTP 请求里可用于变量替换的字段，返回新对象（不修改入参）。 */
export function resolveHttpTemplates(http, variables) {
  const map = variables instanceof Map ? variables : activeVariables(variables);
  const source = http && typeof http === "object" ? http : {};
  const missing = [];
  const resolve = (value) => {
    const result = resolveTemplate(value, map);
    collectMissing(missing, result);
    return result.text;
  };
  const resolveRows = (rows) =>
    (Array.isArray(rows) ? rows : []).map((row) => {
      if (!row || typeof row !== "object") return row;
      return { ...row, name: resolve(row.name), value: resolve(row.value) };
    });
  // 只展开当前 bodyType 真正会用到的字段：切换类型后草稿里可能还留着上一份
  // 正文（旧的 JSON / 旧表单行），它们不会被发送，却曾因为含缺失变量挡住请求。
  const editor = bodyTypeSpec(normalizeBodyType(source.bodyType)).editor;
  const usesRawBody = editor === "raw";
  const usesFormRows = editor === "kv" || editor === "multipart";
  return {
    http: {
      ...source,
      url: resolve(source.url),
      params: resolveRows(source.params),
      headers: resolveRows(source.headers),
      bodyText: usesRawBody ? resolve(source.bodyText) : source.bodyText,
      formRows: usesFormRows ? resolveRows(source.formRows) : source.formRows,
    },
    missing,
  };
}

/** 展开 gRPC 请求里可用于变量替换的字段（目标、metadata、消息）。 */
export function resolveGrpcTemplates(grpc, variables) {
  const map = variables instanceof Map ? variables : activeVariables(variables);
  const source = grpc && typeof grpc === "object" ? grpc : {};
  const missing = [];
  const resolve = (value) => {
    const result = resolveTemplate(value, map);
    collectMissing(missing, result);
    return result.text;
  };
  const resolveRows = (rows) =>
    (Array.isArray(rows) ? rows : []).map((row) => {
      if (!row || typeof row !== "object") return row;
      return { ...row, name: resolve(row.name), value: resolve(row.value) };
    });
  const messages = (Array.isArray(source.messages) ? source.messages : []).map((text) => resolve(text));
  return { grpc: { ...source, target: resolve(source.target), metadata: resolveRows(source.metadata), messages }, missing };
}

/**
 * 展开 WebSocket 请求里的变量（URL、握手头、子协议、消息正文）。
 *
 * 与 HTTP / gRPC 的展开共用 resolveTemplate：缺失变量在发送前统一提示，
 * 状态里始终保留 `{{name}}` 原文，换环境重放才有意义。
 */
export function resolveWsTemplates(ws, variables) {
  const map = variables instanceof Map ? variables : activeVariables(variables);
  const source = ws && typeof ws === "object" ? ws : {};
  const missing = [];
  const resolve = (value) => {
    const result = resolveTemplate(value, map);
    collectMissing(missing, result);
    return result.text;
  };
  const headers = (Array.isArray(source.headers) ? source.headers : []).map((row) => {
    if (!row || typeof row !== "object") return row;
    return { ...row, name: resolve(row.name), value: resolve(row.value) };
  });
  return {
    ws: {
      ...source,
      url: resolve(source.url),
      headers,
      subprotocols: normalizeSubprotocols(source.subprotocols).map((name) => resolve(name)),
      messageText: resolve(source.messageText),
    },
    missing,
  };
}

/** 变量名的合法性；空串表示合法。 */
export function variableNameIssue(name) {
  const value = String(name ?? "").trim();
  if (!value) return "empty";
  if (!VARIABLE_NAME_PATTERN.test(value)) return "invalid";
  return null;
}

/**
 * 一批变量行的上限检查；没有问题返回 null。
 *
 * 只统计有名字的行：编辑器里刚加的空行不该占额度，否则点几下「新增」就到顶了。
 */
export function variableRowsIssue(rows, limit = VARIABLE_COUNT_LIMIT) {
  const list = (Array.isArray(rows) ? rows : []).filter((row) => row && String(row.name || "").trim());
  if (limit > 0 && list.length > limit) return { reason: "count", limit };
  for (const row of list) {
    if (byteLength(String(row.value ?? "")) > VARIABLE_VALUE_LIMIT) {
      return { reason: "value", name: String(row.name || "").trim(), limit: VARIABLE_VALUE_LIMIT };
    }
  }
  return null;
}

/**
 * 变量集持久化后的字节数（口径与 `storage.set` 的取值一致）。
 *
 * 序列化失败返回 Infinity：宁可判成超限，也不要把一个写不进去的对象当成合法。
 */
export function variablesByteSize(variables) {
  try {
    return byteLength(JSON.stringify(variables ?? null));
  } catch {
    return Infinity;
  }
}

/**
 * 变量集是否超出单值预算；超出时返回 `{ reason, size, limit }`。
 *
 * 调用方在 update 之前用它拦住写入，保证"界面里的变量"与"存储里的变量"一致。
 */
export function variablesBudgetIssue(variables, limit = VARIABLES_BYTE_LIMIT) {
  const size = variablesByteSize(variables);
  if (Number.isFinite(size) && size <= limit) return null;
  return { reason: "budget", size, limit };
}

/** 一批变量里重复出现的名字（第二个及之后），供编辑器提示。 */
export function duplicateVariableNames(rows) {
  const seen = new Set();
  const duplicates = [];
  for (const row of Array.isArray(rows) ? rows : []) {
    const name = String(row?.name || "").trim();
    if (!name) continue;
    if (seen.has(name)) {
      if (!duplicates.includes(name)) duplicates.push(name);
      continue;
    }
    seen.add(name);
  }
  return duplicates;
}

/**
 * 解析 Postman Environment JSON。
 *
 * 只认 `values: [{ key, value, enabled, type }]` 这一种形状；`type: "secret"`
 * 映射成 secret，导出时默认跳过。解析不出 values 时返回 null，由调用方提示
 * "不是 Postman 环境文件"，而不是静默生成一个空环境。
 */
export function parsePostmanEnvironment(value) {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const values = Array.isArray(value.values) ? value.values : null;
  if (!values) return null;
  const variables = [];
  for (const item of values) {
    if (!item || typeof item !== "object") continue;
    const name = String(item.key ?? item.name ?? "").trim();
    if (!name) continue;
    variables.push({
      name,
      value: item.value === undefined || item.value === null ? "" : String(item.value),
      enabled: item.enabled !== false,
      secret: String(item.type || "").toLowerCase() === "secret",
    });
  }
  const name = String(value.name || "").trim();
  return { name, variables };
}

/**
 * 生成 Postman Environment JSON。
 *
 * `includeSecrets` 默认 false：环境文件经常被贴进工单或提交进仓库，
 * secret 变量默认不落进导出物。
 */
export function postmanEnvironmentJson(name, rows, options = {}) {
  const includeSecrets = options.includeSecrets === true;
  const values = [];
  for (const row of Array.isArray(rows) ? rows : []) {
    const key = String(row?.name || "").trim();
    if (!key) continue;
    if (row.secret && !includeSecrets) continue;
    values.push({
      key,
      value: row.value === undefined || row.value === null ? "" : String(row.value),
      type: row.secret ? "secret" : "default",
      enabled: row.enabled !== false,
    });
  }
  return {
    name: String(name || "").trim() || "Environment",
    values,
    _postman_variable_scope: "environment",
  };
}

/** `.env` 里需要引号包裹的值：空白、引号、`#`、换行都会破坏裸值。 */
function quoteEnvValue(value) {
  const text = String(value ?? "");
  if (!/[\s"'#\\]/.test(text)) return text;
  return `"${text.replace(/\\/g, "\\\\").replace(/"/g, '\\"').replace(/\r/g, "\\r").replace(/\n/g, "\\n")}"`;
}

/** 生成 `.env` 文本；secret 默认跳过，注释行写明来源环境。 */
export function envFileText(name, rows, options = {}) {
  const includeSecrets = options.includeSecrets === true;
  const lines = [`# ${String(name || "").trim() || "Environment"}`];
  for (const row of Array.isArray(rows) ? rows : []) {
    const key = String(row?.name || "").trim();
    if (!key) continue;
    if (row.secret && !includeSecrets) continue;
    lines.push(`${key}=${quoteEnvValue(row.value)}`);
  }
  return `${lines.join("\n")}\n`;
}

/**
 * 解析 `.env` 文本。
 *
 * README 一直承诺可以导入 `.env`，实现里却只有导出。这里补齐最小可用子集：
 * 注释、空行、`export ` 前缀、单双引号、常见转义，以及未加引号时的行尾注释。
 * 变量名沿用与模板一致的规则，非法名直接跳过而不是塞进环境。
 *
 * @returns {{ name: string, value: string, enabled: boolean, secret: boolean }[]}
 */
export function parseEnvFile(text) {
  const rows = [];
  const seen = new Set();
  for (const rawLine of String(text ?? "").split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;
    // `export` 后面可能跟多个空格或制表符，按空白切而不是固定 7 个字符。
    const body = /^export\s+/.test(line) ? line.replace(/^export\s+/, "").trim() : line;
    const separator = body.indexOf("=");
    if (separator <= 0) continue;
    const name = body.slice(0, separator).trim();
    if (!name || !VARIABLE_NAME_PATTERN.test(name) || seen.has(name)) continue;
    seen.add(name);
    rows.push({ name, value: parseEnvValue(body.slice(separator + 1)), enabled: true, secret: false });
  }
  return rows;
}

/**
 * 去掉一层的引号并还原转义；未加引号时把 ` #` 之后当注释。
 *
 * 引号必须按键值本身判断，不能要求整段文本以引号结尾：`.env` 里常见
 * `KEY="value" # 注释`，按结尾判断会把引号和注释一起吞进值里。
 */
function parseEnvValue(raw) {
  const text = String(raw ?? "").trim();
  if (text.startsWith('"')) {
    const end = closingDoubleQuote(text);
    if (end > 0) return unescapeEnvDouble(text.slice(1, end));
  } else if (text.startsWith("'")) {
    // 单引号在 shell 里是字面量，不做转义还原。
    const end = text.indexOf("'", 1);
    if (end > 0) return text.slice(1, end);
  }
  const comment = text.indexOf(" #");
  return (comment >= 0 ? text.slice(0, comment) : text).trim();
}

/** 双引号值里跳过 `\"` 找闭合引号；返回 -1 表示没有闭合。 */
function closingDoubleQuote(text) {
  for (let index = 1; index < text.length; index += 1) {
    if (text[index] === "\\") {
      index += 1;
      continue;
    }
    if (text[index] === '"') return index;
  }
  return -1;
}

function unescapeEnvDouble(value) {
  return value.replace(/\\(["\\nrt])/g, (whole, escape) => ({ '"': '"', "\\": "\\", n: "\n", r: "\r", t: "\t" })[escape] ?? whole);
}

/**
 * 新建一行表单部件；文本字段与文件部件共用一个列表，靠 kind 区分。
 * @returns {{ kind: "text" | "file", name: string, value: string, files: Array<object>, enabled: boolean }}
 */
export function blankFormRow(kind = "text") {
  return {
    kind: kind === "file" ? "file" : "text",
    name: "",
    value: "",
    files: [],
    enabled: true,
  };
}

/**
 * 归一化表单行。
 *
 * 只保留有内容可发的行（文本行要有字段名或值，文件行至少挂一个文件）；文件内容与
 * 暂存 id 都不进快照，恢复后 files 里没有 uploadId，UI 据此提示重新选择。
 * 旧快照里的单文件字段（fileName / size / contentBase64）会迁移成 files[0]。
 */
export function normalizeFormRows(value) {
  if (!Array.isArray(value)) return [];
  const rows = [];
  for (const item of value) {
    if (!item || typeof item !== "object") continue;
    const kind = item.kind === "file" ? "file" : "text";
    const name = item.name === undefined || item.name === null ? "" : String(item.name);
    const enabled = item.enabled !== false;
    if (kind === "file") {
      const files = normalizeFormFiles(item);
      if (!files.length) continue;
      rows.push({ kind, name, value: "", files, enabled });
      continue;
    }
    const value = item.value === undefined || item.value === null ? "" : String(item.value);
    if (!name.trim() && !value) continue;
    rows.push({ kind, name, value, files: [], enabled });
  }
  return rows;
}

/** 归一化一行里的文件列表；兼容合并前的单文件行。 */
export function normalizeFormFiles(item) {
  const raw = Array.isArray(item.files)
    ? item.files
    : item.fileName
      ? [{ fileName: item.fileName, contentType: item.contentType, size: item.size }]
      : [];
  const files = [];
  for (const entry of raw) {
    if (!entry || typeof entry !== "object") continue;
    const fileName = String(entry.fileName || "").trim();
    if (!fileName) continue;
    const size = Number(entry.size);
    files.push({
      id: typeof entry.id === "string" && entry.id ? entry.id : uid(),
      fileName,
      contentType: typeof entry.contentType === "string" ? entry.contentType : "",
      size: Number.isFinite(size) && size > 0 ? Math.round(size) : 0,
      // 暂存 id 只属于当前运行期；快照里不写，恢复后自然为空。
      uploadId: "",
      status: "missing",
      progress: 0,
    });
  }
  return files;
}

/** 启用的文件行里挂着的文件，按行展开。 */
export function formFileEntries(rows) {
  const entries = [];
  for (const row of Array.isArray(rows) ? rows : []) {
    if (!row || row.enabled === false || row.kind !== "file") continue;
    for (const file of Array.isArray(row.files) ? row.files : []) entries.push({ row, file });
  }
  return entries;
}

export function formFileCount(rows) {
  return formFileEntries(rows).length;
}

/** 文件原始字节合计，用来和 MULTIPART_TOTAL_LIMIT 比较（文本行不占额度）。 */
export function multipartTotalBytes(rows) {
  return formFileEntries(rows).reduce((sum, entry) => sum + (Number(entry.file.size) || 0), 0);
}

/** 选择文件后先做配额预检，避免把 60 MB 传进 sidecar 才被拒绝。 */
export function planFormFiles(rows, items, options = {}) {
  const list = Array.isArray(rows) ? rows : [];
  const replaceRow = Number.isInteger(options.rowIndex) ? list[options.rowIndex] : null;
  const replaced =
    options.fileId && replaceRow?.kind === "file"
      ? (replaceRow.files || []).find((file) => file.id === options.fileId)
      : null;
  let total = multipartTotalBytes(list) - (Number(replaced?.size) || 0);
  let count = formFileCount(list) - (replaced ? 1 : 0);

  const accepted = [];
  const rejected = [];
  for (const item of Array.isArray(items) ? items : []) {
    const size = Number(item.size) || 0;
    if (item.error === "size" || item.error === "read") {
      rejected.push({ fileName: item.fileName, reason: item.error, source: item });
      continue;
    }
    if (size > MULTIPART_FILE_LIMIT) {
      rejected.push({
        fileName: item.fileName,
        reason: "size",
        size,
        limit: MULTIPART_FILE_LIMIT,
        source: item,
      });
      continue;
    }
    if (count >= MULTIPART_FILE_COUNT_LIMIT) {
      rejected.push({
        fileName: item.fileName,
        reason: "count",
        current: count,
        limit: MULTIPART_FILE_COUNT_LIMIT,
        source: item,
      });
      continue;
    }
    if (total + size > MULTIPART_TOTAL_LIMIT) {
      rejected.push({
        fileName: item.fileName,
        reason: "total",
        size,
        total: total + size,
        limit: MULTIPART_TOTAL_LIMIT,
        source: item,
      });
      continue;
    }
    total += size;
    count += 1;
    accepted.push(item);
  }
  return { accepted, rejected };
}

/** 常见扩展名到 Content-Type；识别不出时按二进制流处理。 */
const MULTIPART_CONTENT_TYPES = {
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
  svg: "image/svg+xml",
  pdf: "application/pdf",
  json: "application/json",
  xml: "application/xml",
  txt: "text/plain",
  csv: "text/csv",
  zip: "application/zip",
  gz: "application/gzip",
  tar: "application/x-tar",
  mp4: "video/mp4",
  mp3: "audio/mpeg",
  wav: "audio/wav",
};

export function guessContentType(fileName) {
  const name = String(fileName || "");
  const dot = name.lastIndexOf(".");
  const extension = dot >= 0 ? name.slice(dot + 1).toLowerCase() : "";
  return MULTIPART_CONTENT_TYPES[extension] || "application/octet-stream";
}

/**
 * 归一化 gRPC 请求消息列表。
 *
 * 新快照写的是 `messages` 数组；旧快照只有单条 `message` 字符串，这里顺手迁移，
 * 避免升级后打开历史记录发现请求体是空的。空数组视为"没填过"，回退到默认值。
 * 旧版本的默认值 `{\n  \n}` 是纯占位，语义等于空消息，统一清空以免被误认为是真内容。
 */
export function normalizeGrpcMessages(grpc) {
  const rows = Array.isArray(grpc?.messages)
    ? grpc.messages.filter((item) => typeof item === "string")
    : typeof grpc?.message === "string"
      ? [grpc.message]
      : [];
  return trimGrpcMessages(rows.map(blankGrpcTemplate));
}

/**
 * 去掉尾部空消息，至少保留一条。
 *
 * 多消息编辑器里"加了但没填"的空消息没有信息量；不清理的话保存、恢复或切换方法后
 * 会看到一长串空编辑器，很容易被误认为"默认有 N 个消息"。
 */
export function trimGrpcMessages(messages) {
  const rows = (Array.isArray(messages) ? messages : []).filter((item) => typeof item === "string");
  let end = rows.length;
  while (end > 1 && !String(rows[end - 1] || "").trim()) end -= 1;
  return end > 0 ? rows.slice(0, end) : [""];
}

/** 空的大括号消息等价于空消息；旧快照里的 `{}` 占位统一清空。 */
export function blankGrpcTemplate(value) {
  const text = typeof value === "string" ? value : "";
  return /^\{\s*\}$/.test(text) ? "" : text;
}

/**
 * 归一化导入的 proto 文件。
 *
 * 前端只保留 basename 作为文件名：浏览器多选文件时拿不到目录结构，后端也按
 * basename 编译，两边保持一致。同名文件后导入的覆盖先导入的。
 */
export function normalizeGrpcProtoFiles(value) {
  if (!Array.isArray(value)) return [];
  const files = [];
  const seen = new Set();
  for (const item of value) {
    if (!item || typeof item !== "object") continue;
    const rawName = String(item.name || "").trim().replace(/\\/g, "/");
    const name = rawName.slice(rawName.lastIndexOf("/") + 1);
    const content = typeof item.content === "string" ? item.content : "";
    if (!name || !content.trim()) continue;
    if (seen.has(name)) continue;
    seen.add(name);
    files.push({ name, content });
  }
  return files;
}

/** 取文件名本身，和后端 normalizeProtoName 的 basename 规则一致。 */
function protoBaseName(value) {
  return String(value || "")
    .trim()
    .replace(/\\/g, "/")
    .split("/")
    .pop();
}

/** 与后端 normalizeProtoImports 同一条规则：import 只认 basename，google/protobuf/* 是内置的。 */
const PROTO_IMPORT_PATTERN = /^[ \t]*import[ \t]+(?:public[ \t]+|weak[ \t]+)?"([^"\r\n]+)"/gm;

/** 读出一段 proto 源码 import 的其他文件（basename，已跳过内置的 google/protobuf/*）。 */
function protoImportsOf(content) {
  const imports = [];
  for (const match of String(content || "").matchAll(PROTO_IMPORT_PATTERN)) {
    const path = match[1];
    if (path.startsWith("google/protobuf/")) continue;
    const target = protoBaseName(path);
    if (!target || imports.includes(target)) continue;
    imports.push(target);
  }
  return imports;
}

/** 找出直接 import 了指定文件的那些文件（删除前用来提示"会把谁弄坏"）。 */
export function protoDependents(files, name) {
  const target = protoBaseName(name);
  const dependents = [];
  for (const file of files) {
    const base = protoBaseName(file.name);
    if (!base || base === target) continue;
    if (protoImportsOf(file.content).includes(target)) dependents.push(base);
  }
  return dependents.sort();
}

/**
 * 找出因缺少 import 而编译不过的文件。
 *
 * 只用于界面提示：编译的权威判定仍在 sidecar，漏报就退回后端报错。规则刻意和后端
 * 保持一致（去掉目录前缀、跳过 google/protobuf/*），注释掉的 import 不会被匹配到。
 *
 * @param {{ name: string, content: string }[]} files
 * @returns {{ missing: Map<string, string[]>, broken: Set<string> }}
 *   missing：缺失的文件名 → 直接依赖它的文件；broken：自身或依赖链上有缺失的文件。
 */
export function protoImportGaps(files) {
  const names = files.map((file) => protoBaseName(file.name));
  const present = new Set(names);
  const imports = new Map();
  const directMissing = new Map();

  for (const file of files) {
    const name = protoBaseName(file.name);
    const wanted = protoImportsOf(file.content);
    imports.set(name, wanted);
    const absent = wanted.filter((target) => !present.has(target));
    if (absent.length) directMissing.set(name, absent);
  }

  const missing = new Map();
  for (const [name, absent] of directMissing) {
    for (const target of absent) missing.set(target, [...(missing.get(target) || []), name]);
  }

  // 依赖链上有坏文件也算坏：删掉 common.proto 时 chain_top.proto 同样无法编译。
  const broken = new Set(directMissing.keys());
  for (let changed = true; changed; ) {
    changed = false;
    for (const [name, wanted] of imports) {
      if (broken.has(name)) continue;
      if (!wanted.some((target) => broken.has(target))) continue;
      broken.add(name);
      changed = true;
    }
  }

  return { missing, broken };
}

/** 目录路径归一化：统一分隔符、去重斜杠、去首尾斜杠。 */
export function normalizeFolder(value) {
  return String(value || "")
    .trim()
    .replace(/\s+/g, " ")
    .replace(/\\/g, "/")
    .replace(/\/{2,}/g, "/")
    .replace(/^\/+|\/+$/g, "");
}

export function folderParent(folder) {
  const value = normalizeFolder(folder);
  const index = value.lastIndexOf("/");
  return index > 0 ? value.slice(0, index) : "";
}

/** 返回 `a`、`a/b`、`a/b/c` 这样的全部祖先路径。 */
export function folderAncestors(folder) {
  const value = normalizeFolder(folder);
  if (!value) return [];
  const parts = value.split("/");
  const paths = [];
  for (let index = 1; index <= parts.length; index += 1) paths.push(parts.slice(0, index).join("/"));
  return paths;
}

/** 合并已保存请求所在目录与显式登记的目录，得到完整目录列表。 */
export function collectFolders(folderIndex, savedIndex) {
  const folders = new Set((folderIndex || []).map(normalizeFolder).filter(Boolean));
  for (const item of savedIndex || []) {
    const folder = normalizeFolder(item.folder);
    if (folder) for (const path of folderAncestors(folder)) folders.add(path);
  }
  return [...folders].sort((a, b) => a.localeCompare(b));
}

/** 某个类型的默认 Content-Type（multipart 与 none 为空串）。 */
export function contentTypeForBody(bodyType) {
  return bodyTypeSpec(normalizeBodyType(bodyType)).contentType;
}

/**
 * 把启用的参数行合并进 URL。
 *
 * 返回 null 表示 URL 非法，调用方需要据此提示用户，而不是静默发送一个坏请求。
 */
export function buildRequestUrl(rawUrl, params) {
  const raw = String(rawUrl || "").trim();
  if (!raw) return null;
  // 空 host 会被 `new URL` 静默改写语义：`new URL("https:///v1/pets")` 的 host 变成
  // "v1"，请求就发到了 v1 这台主机。先按字面检查 authority，再交给 URL 解析。
  const authority = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\/([^/?#]*)/.exec(raw);
  if (!authority || !authority[1].trim()) return null;
  let parsed;
  try {
    parsed = new URL(raw);
  } catch {
    return null;
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
  for (const row of params || []) {
    if (row.enabled === false) continue;
    const name = String(row.name || "").trim();
    if (!name) continue;
    // 缺失的值归一成空串：直接把 undefined 交给 URLSearchParams 会生成 `?a=undefined`。
    const value = row.value === undefined || row.value === null ? "" : row.value;
    parsed.searchParams.append(name, value);
  }
  return parsed.toString();
}

/**
 * 把表单键值行拼成 application/x-www-form-urlencoded 正文。
 *
 * 用 URLSearchParams 而不是手写 `encodeURIComponent`：空格要编码成 `+`，
 * 且和浏览器 / curl 的 `--data-urlencode` 行为一致。
 */
export function buildFormBody(rows) {
  const params = new URLSearchParams();
  for (const row of rows || []) {
    if (row.enabled === false) continue;
    const name = String(row.name || "").trim();
    if (!name) continue;
    params.append(name, row.value === undefined || row.value === null ? "" : String(row.value));
  }
  return params.toString();
}

/** 把旧快照里的 urlencoded 正文解析成键值行；解析不出内容时返回空数组。 */
export function parseFormBody(text) {
  const raw = typeof text === "string" ? text.trim() : "";
  if (!raw) return [];
  const rows = [];
  for (const pair of raw.split("&")) {
    if (!pair) continue;
    const separator = pair.indexOf("=");
    const rawName = separator < 0 ? pair : pair.slice(0, separator);
    const rawValue = separator < 0 ? "" : pair.slice(separator + 1);
    rows.push({ name: decodeFormComponent(rawName), value: decodeFormComponent(rawValue), enabled: true });
  }
  return rows;
}

/** 解码单个 urlencoded 片段；非法转义保留原文，避免整条正文被丢掉。 */
function decodeFormComponent(value) {
  const text = String(value || "").replace(/\+/g, " ");
  try {
    return decodeURIComponent(text);
  } catch {
    return text;
  }
}

/**
 * 请求头里应该补的 Content-Type。
 *
 * multipart 的 boundary 只有 sidecar 知道，这里返回空串、由后端设置；
 * 其余类型取注册表里的默认值，none 没有正文也就没有 Content-Type。
 */
export function httpContentType(http) {
  const spec = bodyTypeSpec(normalizeBodyType(http?.bodyType));
  return spec.generated ? "" : spec.contentType;
}

/**
 * 把表单行拆成 sidecar 需要的文本字段与文件部件。
 *
 * 文件只传 uploadId（内容已经分块暂存在 sidecar），字段名留空时统一用 "file"，
 * 不会把文件名当成字段名，也不会覆盖用户填过的值。
 */
export function multipartPayload(rows) {
  const fields = [];
  const files = [];
  for (const row of Array.isArray(rows) ? rows : []) {
    if (!row || row.enabled === false) continue;
    const name = String(row.name || "").trim();
    if (row.kind === "file") {
      for (const file of Array.isArray(row.files) ? row.files : []) {
        if (!file?.uploadId) continue;
        files.push({
          name: name || MULTIPART_DEFAULT_PART_NAME,
          fileName: file.fileName || "file",
          contentType: file.contentType || guessContentType(file.fileName),
          uploadId: file.uploadId,
        });
      }
      continue;
    }
    if (name) fields.push({ name, value: row.value === undefined || row.value === null ? "" : String(row.value) });
  }
  return { fields, files };
}

/**
 * 组装 HTTP 正文参数。
 *
 * 纯函数：表单按内容自动选择编码——有文件（或勾了强制 multipart）时只把字段与文件
 * 交给 sidecar，由后端生成 boundary 与 Content-Type；否则在这里拼 urlencoded 正文。
 * 发送前的体积校验留在 store。
 */
export function buildBodyParams(http) {
  const spec = bodyTypeSpec(normalizeBodyType(http?.bodyType));
  if (spec.editor === "multipart") {
    return { bodyEncoding: "multipart", bodyText: "", multipart: multipartPayload(http.formRows || []) };
  }
  if (spec.editor === "kv") {
    const rows = (Array.isArray(http.formRows) ? http.formRows : []).filter((row) => row.kind !== "file");
    return { bodyEncoding: "text", bodyText: buildFormBody(rows) };
  }
  return {
    bodyEncoding: spec.editor === "none" ? "none" : "text",
    bodyText: spec.editor === "none" ? "" : http.bodyText,
  };
}

/**
 * 校验 JSON 正文，返回带行列的错误；没有问题或正文为空时返回 null。
 *
 * 发送前拦截用的是和「格式化」同一个 JSON.parse。错误位置优先取 V8 消息里现成的
 * `line N column M`，退一步再用 `position N` 自己换算；都取不到时 line/column 为 0，
 * 界面只显示消息。
 */
export function jsonIssue(text) {
  const raw = typeof text === "string" ? text : "";
  if (!raw.trim()) return null;
  try {
    JSON.parse(raw);
    return null;
  } catch (error) {
    const message = String(error?.message || "Invalid JSON");
    const lineColumn = /line (\d+) column (\d+)/i.exec(message);
    if (lineColumn) return { message, line: Number(lineColumn[1]), column: Number(lineColumn[2]) };
    const position = /position (\d+)/i.exec(message);
    if (position) {
      const offset = Number(position[1]);
      const before = raw.slice(0, offset);
      return {
        message,
        line: before.split("\n").length,
        column: offset - before.lastIndexOf("\n"),
      };
    }
    return { message, line: 0, column: 0 };
  }
}

/** 拼出发送用的请求头，并在用户没填 Content-Type 时补上推断出的值。 */
export function buildHeaders(headers, contentType) {
  const result = [];
  for (const row of headers || []) {
    if (row.enabled === false) continue;
    const name = String(row.name || "").trim();
    if (!name) continue;
    result.push({ name, value: row.value });
  }
  if (contentType && !result.some((header) => header.name.toLowerCase() === "content-type")) {
    result.push({ name: "Content-Type", value: contentType });
  }
  return result;
}

/** 收集启用的键值行，用于 gRPC metadata 等场景。 */
export function enabledEntries(rows) {
  const result = [];
  for (const row of rows || []) {
    if (row.enabled === false) continue;
    const name = String(row.name || "").trim();
    if (!name) continue;
    result.push({ name, value: row.value });
  }
  return result;
}

export function byteLength(text) {
  return new TextEncoder().encode(String(text ?? "")).length;
}

export function truncate(text, limit) {
  const value = String(text || "");
  return value.length > limit ? `${value.slice(0, limit - 1)}…` : value;
}

/** 支持导入的集合文件扩展名（JSON / YAML）。 */
export function isCollectionFileName(name) {
  return /\.(json|ya?ml)$/i.test(String(name || "").trim());
}

/**
 * 警告 / 跳过原因到文案键的映射。
 *
 * 后端只返回稳定的 code 与定位信息，文案在前端翻译；新增 code 时这里和
 * internal/collection 里的常量要同步。
 */
export const COLLECTION_NOTICE_KEYS = {
  externalRef: "noticeExternalRef",
  circularRef: "noticeCircularRef",
  missingRef: "noticeMissingRef",
  refsUnresolved: "noticeRefsUnresolved",
  webhooksIgnored: "noticeWebhooksIgnored",
  missingServer: "noticeMissingServer",
  authPlaceholder: "noticeAuthPlaceholder",
  unsupportedAuth: "noticeUnsupportedAuth",
  unsupportedBody: "noticeUnsupportedBody",
  unsupportedHeaders: "noticeUnsupportedHeaders",
  multipartFilesDropped: "noticeMultipartFilesDropped",
  folderVariablesIgnored: "noticeFolderVariablesIgnored",
  missingCollectionVariable: "noticeMissingCollectionVariable",
  skippedProtocol: "noticeSkippedProtocol",
  unsupportedMethod: "noticeUnsupportedMethod",
  invalidUrl: "noticeInvalidUrl",
  duplicateOperation: "noticeDuplicateOperation",
  duplicateServer: "noticeDuplicateServer",
  invalidJsonBody: "noticeInvalidJsonBody",
  tooDeep: "noticeTooDeep",
  // 0.1.4 新增：server 变量缺默认值、Postman 路径变量缺值、body 与表单冲突。
  missingServerVariable: "noticeMissingServerVariable",
  missingPathVariable: "noticeMissingPathVariable",
  bodyIgnored: "noticeBodyIgnored",
};

/** 集合格式到文案键的映射，供预览面板显示本地化名称。 */
export const COLLECTION_FORMAT_KEYS = {
  openapi3: "formatOpenAPI",
  openapi31: "formatOpenAPI31",
  swagger2: "formatSwagger",
  postman: "formatPostman",
};

/** 取一条提示的文案键；未知 code 回退到通用条目，至少不显示裸英文 code。 */
export function collectionNoticeKey(code) {
  return COLLECTION_NOTICE_KEYS[code] || "noticeOther";
}

/** 把任意名称收敛成安全文件名：去掉路径分隔符、控制字符与首部点号。 */
export function safeFileName(value, fallback = "export") {
  const name = String(value || "")
    .trim()
    .replace(/[\\/:*?"<>|\u0000-\u001f]/g, "-")
    .replace(/\s+/g, " ")
    .replace(/^\.+/, "")
    .slice(0, 80)
    .trim();
  return name || fallback;
}

export function formatBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${Number((bytes / 1024).toFixed(1))} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${Number((bytes / (1024 * 1024)).toFixed(2))} MB`;
  // GB 去掉多余的 .00：5 GB 比 5.00 GB 好读。
  return `${Number((bytes / (1024 * 1024 * 1024)).toFixed(2))} GB`;
}

export function uid() {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") return crypto.randomUUID();
  return `id-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

/** 响应状态码对应的语义色彩。 */
export function statusTone(value) {
  if (value >= 500) return "err";
  if (value >= 400) return "warn";
  if (value >= 300) return "info";
  return "ok";
}

/** 大小写不敏感地取一个响应头的值；取不到时返回空串。 */
export function headerValue(headers, name) {
  if (!Array.isArray(headers)) return "";
  const wanted = String(name || "").toLowerCase();
  for (const entry of headers) {
    if (String(entry?.name || "").toLowerCase() === wanted) return String(entry?.value || "");
  }
  return "";
}

/**
 * 这次请求是否"期望事件流"。
 *
 * SSE 不是独立协议：`http/send` 拿到响应头后按 Content-Type 自动识别。所以"用户
 * 想调 SSE"只能从请求侧推断——Accept 头声明了 text/event-stream，或者 URL 看起来
 * 是事件流端点。前者是标准做法，后者覆盖"服务端不看 Accept 也照样回事件流"的常见
 * 情况（本仓库 examples/testserver 的 /sse/* 就是）。
 *
 * @param {{ headers?: Array<{ name?: string, value?: string, enabled?: boolean }>, url?: string }} http
 */
export function expectsEventStream(http) {
  const accept = headerValue(
    (http?.headers || []).filter((row) => row?.enabled !== false),
    "accept",
  );
  if (/text\/event-stream/i.test(accept)) return true;
  return /\/sse(\/|$|\?)/i.test(String(http?.url || ""));
}

/**
 * 请求期望事件流、服务端却返回了普通响应时的提示 key；不需要提示时返回空串。
 *
 * 这是 Issue #9「非事件流降级提示」的落点：面板照常展示普通响应，但必须告诉用户
 * "这不是事件流"，否则用户会以为 SSE 调试没生效。
 *
 * @param {{ headers?: Array<object>, url?: string }} http 实际发出的请求
 * @param {{ stream?: { streamId?: string } } | null | undefined} data 响应
 */
export function eventStreamFallbackKey(http, data) {
  if (!data || data.stream?.streamId) return "";
  return expectsEventStream(http) ? "sseFallbackHint" : "";
}

/** Content-Disposition 是否是「附件」：只有 attachment 才表示服务器在给文件。 */
export function isAttachmentDisposition(value) {
  return /^\s*attachment\b/i.test(String(value || ""));
}

/** 文件名只留最后一段，避免把 `../` 或 Windows 路径画到界面上。 */
function displayFileName(value) {
  return String(value || "")
    .trim()
    .split(/[\\/]/)
    .filter(Boolean)
    .pop() || "";
}

/**
 * 从 Content-Disposition 里取文件名，只用于界面展示。
 *
 * 优先 RFC 5987 的 `filename*`（带字符集和百分号编码），退回普通 `filename`；
 * 解析不出来就返回空串，由调用方回落到 URL。
 */
export function dispositionFileName(value) {
  const header = String(value || "");
  if (!header) return "";
  const encoded = /filename\*\s*=\s*([^;]+)/i.exec(header);
  if (encoded) {
    const raw = encoded[1].trim().replace(/^["']|["']$/g, "");
    const parts = raw.split("'");
    const payload = parts.length >= 3 ? parts.slice(2).join("'") : raw;
    try {
      return displayFileName(decodeURIComponent(payload));
    } catch {
      return displayFileName(payload);
    }
  }
  const plain = /filename\s*=\s*(?:"([^"]*)"|([^;]+))/i.exec(header);
  if (!plain) return "";
  return displayFileName(plain[1] ?? plain[2] ?? "");
}

/**
 * 这次响应是不是一份文件。
 *
 * 判断只看响应本身：正文被判定为二进制，或服务器用 Content-Disposition: attachment
 * 明确声明了附件。文本接口（JSON / HTML / 纯文本）不给下载入口——普通调试顺手把响应
 * 存成文件，比「想下载时找不到按钮」更容易让人误会。
 *
 * 所以下载入口是「拿到响应之后」才出现的：请求发出前无从判断对方要返回什么。
 */
export function isDownloadResponse(response) {
  if (!response || response.kind !== "done" || response.protocol !== "http") return false;
  const data = response.data;
  if (!data) return false;
  if (data.bodyKind === "binary") return true;
  return isAttachmentDisposition(headerValue(data.headers, "content-disposition"));
}

/**
 * 文件响应的完整大小（字节）；判断不出来时返回 0。
 *
 * 优先读 `Content-Length`：正文可能在展示上限（3 MB）处被截断，`sizeBytes` 只是"读进
 * 内存的长度"，而 `Content-Length` 是这次响应的真实总字节数——下载保存的就是这么多。
 * 响应头里没有（chunked）时退回 `sizeBytes`，但只在正文没被截断时才可信：截断后它的
 * 值是把上限，报出来会让人以为文件就这么大。
 */
export function responseFileSizeBytes(data) {
  const declared = Number(headerValue(data?.headers, "content-length"));
  if (Number.isFinite(declared) && declared > 0) return declared;
  if (data?.truncated) return 0;
  const received = Number(data?.sizeBytes);
  return Number.isFinite(received) && received > 0 ? received : 0;
}

/**
 * 把一份快照叠加到当前请求状态上。
 *
 * 草稿、已保存请求和历史记录都走这里，保证反序列化时的容错规则只有一份：
 * 字段缺失或类型不对时回落到默认值，而不是把坏数据塞进表单。
 *
 * @param {any} snapshot
 * @param {{ httpTimeoutMs?: number, grpcTimeoutMs?: number }} [settings]
 *   用户设置的默认超时；旧快照没有 timeoutMs 时用它补齐。
 */
/**
 * 恢复表单行，兼容几种旧快照：
 * - `formRows`：当前格式（文本 / 文件混排，文件行可挂多个文件）；
 * - `multipartRows`：multipart 类型合并前的混排行；
 * - `formFields`：更早的 urlencoded 键值行；
 * - `bodyText`：最早只有 urlencoded 文本。
 */
function restoreFormRows(http, bodyType) {
  if (Array.isArray(http.formRows)) return normalizeFormRows(http.formRows);
  if (Array.isArray(http.multipartRows)) return normalizeFormRows(http.multipartRows);
  if (Array.isArray(http.formFields)) {
    return normalizeFormRows(http.formFields.map((row) => ({ ...row, kind: "text" })));
  }
  if (bodyType !== "form" || typeof http.bodyText !== "string") return [];
  return normalizeFormRows(parseFormBody(http.bodyText).map((row) => ({ ...row, kind: "text" })));
}

export function applySnapshot(snapshot, settings) {
  const defaults = normalizeSettings(settings);
  const next = {
    protocol: "http",
    http: defaultHttp(defaults),
    grpc: defaultGrpc(defaults),
    ws: defaultWs(defaults),
    responseTab: "body",
  };
  if (!snapshot || typeof snapshot !== "object") return next;

  // 旧版本把 SSE 存成独立协议；配置就是 http 那一块，直接按 HTTP 加载。
  if (snapshot.protocol === "grpc") next.protocol = "grpc";
  if (snapshot.protocol === "ws") next.protocol = "ws";

  const http = snapshot.http && typeof snapshot.http === "object" ? snapshot.http : {};
  const rawBodyType = typeof http.bodyType === "string" ? http.bodyType : "none";
  const formRows = restoreFormRows(http, rawBodyType);
  // 合并期快照用 forceMultipart / 文件行表示"发 multipart"；现在类型显式，
  // 打开这类旧请求时直接收敛到 multipart，界面不会再出现那个勾选框。
  let bodyType = rawBodyType;
  if (bodyType === "form" && (http.forceMultipart === true || formRows.some((row) => row.kind === "file"))) {
    bodyType = "multipart";
  }
  next.http = {
    ...defaultHttp(defaults),
    bodyType,
    method: typeof http.method === "string" && http.method.trim() ? http.method.trim().toUpperCase() : "GET",
    url: typeof http.url === "string" ? http.url : "",
    bodyText: typeof http.bodyText === "string" ? http.bodyText : "",
    formRows,
    params: normalizeKV(http.params),
    headers: normalizeKV(http.headers),
    timeoutMs: clampNumber(http.timeoutMs, defaults.httpTimeoutMs, 1, TIMEOUT_MAX),
    followRedirects: http.followRedirects !== false,
    skipTlsVerify: Boolean(http.skipTlsVerify),
  };
  next.http.bodyType = normalizeBodyType(next.http.bodyType);

  const grpc = snapshot.grpc && typeof snapshot.grpc === "object" ? snapshot.grpc : {};
  next.grpc = {
    ...defaultGrpc(defaults),
    target: typeof grpc.target === "string" ? grpc.target : "",
    service: typeof grpc.service === "string" ? grpc.service : "",
    method: typeof grpc.method === "string" ? grpc.method : "",
    schemaMode: grpc.schemaMode === "file" ? "file" : "reflection",
    protoFiles: normalizeGrpcProtoFiles(grpc.protoFiles),
    metadata: normalizeKV(grpc.metadata),
    messages: normalizeGrpcMessages(grpc),
    timeoutMs: clampNumber(grpc.timeoutMs, defaults.grpcTimeoutMs, 1, TIMEOUT_MAX),
    tls: Boolean(grpc.tls),
    skipTlsVerify: Boolean(grpc.skipTlsVerify),
    stream: normalizeStreamOptions(grpc.stream),
  };

  // WS 块在旧快照里不存在：给默认值即可，界面会显示一个空表单而不是报错。
  const ws = snapshot.ws && typeof snapshot.ws === "object" ? snapshot.ws : {};
  next.ws = {
    ...defaultWs(defaults),
    url: typeof ws.url === "string" ? ws.url : "",
    headers: normalizeKV(ws.headers),
    subprotocols: normalizeSubprotocols(ws.subprotocols),
    messageText: typeof ws.messageText === "string" ? ws.messageText : "",
    timeoutMs: clampNumber(ws.timeoutMs, defaults.httpTimeoutMs, 1, TIMEOUT_MAX),
    skipTlsVerify: Boolean(ws.skipTlsVerify),
  };

  // "request" 是「实际请求」页：快照里保留，回看历史时仍停在原来那一页。
  next.responseTab = ["headers", "request"].includes(snapshot.responseTab) ? snapshot.responseTab : "body";
  return next;
}

/** 生成用于持久化的快照，剔除仅存在于运行期的字段（services / methods）。 */
export function toSnapshot(state) {
  return {
    protocol: state.protocol,
    http: {
      method: state.http.method,
      url: state.http.url,
      params: state.http.params.map((row) => ({ ...row })),
      headers: state.http.headers.map((row) => ({ ...row })),
      bodyType: state.http.bodyType,
      bodyText: state.http.bodyText,
      // 文件内容与暂存 id 故意不落快照：恢复后由 UI 要求重新选择。
      formRows: normalizeFormRows(state.http.formRows).map((row) =>
        row.kind === "file"
          ? {
              kind: "file",
              name: row.name,
              enabled: row.enabled,
              files: row.files.map((file) => ({
                fileName: file.fileName,
                contentType: file.contentType,
                size: file.size,
              })),
            }
          : { kind: "text", name: row.name, value: row.value, enabled: row.enabled },
      ),
      timeoutMs: state.http.timeoutMs,
      followRedirects: state.http.followRedirects,
      skipTlsVerify: state.http.skipTlsVerify,
    },
    grpc: {
      target: state.grpc.target,
      tls: state.grpc.tls,
      skipTlsVerify: state.grpc.skipTlsVerify,
      schemaMode: state.grpc.schemaMode,
      protoFiles: state.grpc.protoFiles.map((file) => ({ ...file })),
      service: state.grpc.service,
      method: state.grpc.method,
      metadata: state.grpc.metadata.map((row) => ({ ...row })),
      messages: trimGrpcMessages(state.grpc.messages),
      timeoutMs: state.grpc.timeoutMs,
      stream: normalizeStreamOptions(state.grpc.stream),
    },
    ws: {
      url: state.ws.url,
      headers: state.ws.headers.map((row) => ({ ...row })),
      subprotocols: normalizeSubprotocols(state.ws.subprotocols),
      messageText: state.ws.messageText,
      timeoutMs: state.ws.timeoutMs,
      skipTlsVerify: state.ws.skipTlsVerify,
    },
    responseTab: state.responseTab,
  };
}

/**
 * 把历史记录收缩到单条存储上限以内。
 *
 * 历史的价值一半在"发过什么请求"（方法、URL、头），正文只是附录：超过宿主单值
 * 上限时先砍正文并标记 truncated，让这条记录仍然可查；砍完还超限（例如 metadata
 * 极长）就交给调用方跳过并提示。绝不静默丢弃。
 *
 * @returns {{ payload: any, truncated: boolean, size: number }}
 */
export function fitHistoryPayload(payload, limit = SAVE_LIMIT) {
  let size = 0;
  try {
    size = byteLength(JSON.stringify(payload));
  } catch {
    size = Infinity;
  }
  if (Number.isFinite(size) && size <= limit) return { payload, truncated: false, size };

  const trimmed = { ...payload, historyTruncated: true };
  if (payload?.http) trimmed.http = { ...payload.http, bodyText: "", formRows: [] };
  if (payload?.grpc) trimmed.grpc = { ...payload.grpc, messages: [] };
  // WS 的消息正文同样只是附录：地址、握手头与子协议才是要留着复用的部分。
  if (payload?.ws) trimmed.ws = { ...payload.ws, messageText: "" };
  let trimmedSize = 0;
  try {
    trimmedSize = byteLength(JSON.stringify(trimmed));
  } catch {
    trimmedSize = Infinity;
  }
  return { payload: trimmed, truncated: true, size: trimmedSize };
}

/** 侧栏显示的一行摘要。 */
export function summarize(payload, untitled) {
  if (payload.protocol === "grpc") {
    const grpc = payload.grpc || {};
    if (grpc.service && grpc.method) return truncate(`${grpc.service}/${grpc.method}`, 54);
    return truncate(grpc.method || grpc.target || untitled, 54);
  }
  if (payload.protocol === "ws") {
    const raw = String(payload.ws?.url || "").trim();
    if (!raw) return truncate(untitled, 54);
    try {
      const parsed = new URL(raw);
      return truncate(`${parsed.host}${parsed.pathname}${parsed.search}` || raw, 54);
    } catch {
      // 非法 URL 就直接用原文，摘要不需要报错。
      return truncate(raw, 54);
    }
  }
  const http = payload.http || {};
  let path = http.url || "";
  try {
    const parsed = new URL(path);
    path = `${parsed.pathname}${parsed.search}`;
  } catch {
    // 非法 URL 就直接用原文，摘要不需要报错。
  }
  return truncate(`${(http.method || "GET").toUpperCase()} ${path}`.trim(), 54);
}

/**
 * 请求方式：HTTP 用大写动词，gRPC 用方法名（服务名在标题里已经能看到）。
 *
 * 侧栏列表只用这一列，避免把「GET /api/users?page=2」这种长摘要塞进第二行。
 */
export function requestMethod(payload) {
  if (!payload) return "";
  if (payload.protocol === "grpc") return String(payload.grpc?.method || "").trim();
  // WS 没有 HTTP 动词：侧栏不该为它编一个 GET 出来。
  if (payload.protocol === "ws") return "";
  return String(payload.http?.method || "GET").trim().toUpperCase();
}

/**
 * 读取索引条目里的请求方式。
 *
 * 旧版本的索引条目只存了 summary，没有单独的 method 字段，这里做一次兜底解析，
 * 免得升级后老请求在侧栏里丢掉方式这一列。
 */
export function entryMethod(item) {
  const explicit = String(item?.method || "").trim();
  if (explicit) return explicit;
  const summary = String(item?.summary || "").trim();
  if (!summary) return "";
  if (item?.protocol === "grpc") {
    const slash = summary.lastIndexOf("/");
    return slash >= 0 ? summary.slice(slash + 1) : summary;
  }
  const token = summary.split(/\s+/)[0].toUpperCase();
  return HTTP_METHODS.includes(token) ? token : "";
}

/**
 * 协议标签色名：HTTP / gRPC / SSE 各一种，由样式表映射到主题 token。
 */
export function protocolTone(protocol) {
  if (protocol === "grpc") return "grpc";
  if (protocol === "ws") return "ws";
  return "http";
}

/** 协议徽标文案：列表里空间有限，统一用大写短标签。 */
export function protocolLabel(protocol) {
  if (protocol === "grpc") return "GRPC";
  if (protocol === "ws") return "WS";
  return "HTTP";
}

/**
 * 顶部协议标签页文案：空间充足，WebSocket 写全称。
 * 侧栏 / 历史列表仍用 protocolLabel 的短标签，两者互不影响。
 */
export function protocolTabLabel(protocol) {
  if (protocol === "ws") return "WebSocket";
  return protocolLabel(protocol);
}

/**
 * 导出弹窗里一条请求的展示形态。
 *
 * 只有 HTTP 能写进 OpenAPI / Swagger / Postman：gRPC 没有对应的文件格式，WS 是
 * 长连接会话、也没有可表达的请求/响应模型。两者都展示出来（让用户知道侧栏里
 * 有这条请求），但都置为不可勾选——否则会出现"已选 3 条、导出 2 条"的困惑。
 *
 * @param {{ protocol?: string, method?: string }} entry
 * @returns {{ method: string, tone: string, disabled: boolean }}
 */
export function exportRowShape(entry) {
  const protocol = entry?.protocol || "http";
  if (protocol === "grpc") return { method: "gRPC", tone: "other", disabled: true };
  if (protocol === "ws") return { method: "WS", tone: "other", disabled: true };
  const method = entry?.method || "GET";
  return { method, tone: methodTone(method), disabled: false };
}

/** 这条请求能否写进导出文件；与后端 build 的 `protocol !== "http"` 跳过规则一致。 */
export function isExportable(entry) {
  return (entry?.protocol || "http") === "http";
}

/**
 * 请求方式标签色名。
 *
 * HTTP 按动词区分（get/post/put/patch/delete/head/options），未知动词退回 other。
 */
export function methodTone(method) {
  const value = String(method || "").trim().toUpperCase();
  return HTTP_METHODS.includes(value) ? value.toLowerCase() : "other";
}

/** 合法 HTTP 方法 token：与后端 validHTTPMethod 同一条规则（1-32 个字母/数字/连字符）。 */
export const METHOD_TOKEN_PATTERN = /^[A-Z0-9-]{1,32}$/;

/**
 * 校验用户手填的方法名；合法返回 null。
 *
 * 后端接受任意合法 token，界面却只列常用动词，所以需要这个入口补上 TRACE、
 * PROPFIND 这类方法。非法值在这里就拦住，不要留到发送时才变成网络错误。
 */
export function methodTokenIssue(value) {
  const method = String(value ?? "").trim().toUpperCase();
  if (!method) return "empty";
  if (!METHOD_TOKEN_PATTERN.test(method)) return "invalid";
  return null;
}

/** 把用户输入的方法名收敛成发送用的写法。 */
export function normalizeMethod(value) {
  return String(value ?? "").trim().toUpperCase();
}

/**
 * 名称里已经带了动词时把它去掉，避免"标签 + 名称"重复成 `GET GET /download`。
 *
 * 只有前缀和实际方法一致才去（名称写成 GET 但方法是 POST 时不动，否则会误导）；
 * 去掉后为空也保留原文，不动用户起的名字。
 */
export function stripMethodPrefix(name, method) {
  const text = String(name || "").trim();
  const verb = String(method || "").trim();
  if (!verb) return text;
  const prefix = `${verb} `;
  if (!text.toLowerCase().startsWith(prefix.toLowerCase())) return text;
  const rest = text.slice(prefix.length).trim();
  return rest || text;
}

/**
 * 侧栏一行里要不要单独显示请求方式。
 *
 * 只有 HTTP 显示动词标签：gRPC 没有 HTTP 动词，方法名本身就在请求名称里，
 * 再放一个标签只会重复并挤占宽度。
 */
export function shouldShowMethod(item) {
  return item?.protocol !== "grpc" && Boolean(entryMethod(item));
}

/**
 * 接口搜索按"用户看到的名称"匹配。
 *
 * 侧栏里的动词由独立标签承担，名称列显示的是去掉前缀后的文本；若拿原始名称匹配，
 * 搜 "get" 会命中所有 GET 请求，所以搜索口径必须和展示保持一致。
 */
export function savedDisplayName(item) {
  return stripMethodPrefix(item?.name || "", entryMethod(item));
}

/** 把搜索词归一成可比较形式：去首尾空白、小写。 */
function normalizeSearchQuery(query) {
  return String(query ?? "").trim().toLowerCase();
}

/**
 * 按名称过滤已保存请求。
 *
 * 空搜索词原样返回传入数组，调用方可以据此判断"没有过滤"而省掉额外分支。
 */
export function filterSavedIndex(savedIndex, query) {
  const items = savedIndex || [];
  const needle = normalizeSearchQuery(query);
  if (!needle) return items;
  return items.filter((item) => savedDisplayName(item).toLowerCase().includes(needle));
}

/**
 * 把名称按命中位置切段，供侧栏高亮渲染：`[{ text, hit }]`。
 *
 * 匹配大小写不敏感，但切出来的是原文片段，显示时的写法不会被改写。
 * 少数语言小写化会改变长度（如 "İ"），那时下标和原文对不上，直接放弃高亮。
 */
export function splitHighlight(text, query) {
  const value = String(text ?? "");
  const needle = normalizeSearchQuery(query);
  if (!value || !needle) return [{ text: value, hit: false }];

  const lowerValue = value.toLowerCase();
  if (lowerValue.length !== value.length) return [{ text: value, hit: false }];

  const parts = [];
  let cursor = 0;
  let at = lowerValue.indexOf(needle);
  while (at >= 0) {
    if (at > cursor) parts.push({ text: value.slice(cursor, at), hit: false });
    parts.push({ text: value.slice(at, at + needle.length), hit: true });
    cursor = at + needle.length;
    at = lowerValue.indexOf(needle, cursor);
  }
  if (cursor === 0) return [{ text: value, hit: false }];
  if (cursor < value.length) parts.push({ text: value.slice(cursor), hit: false });
  return parts;
}

/**
 * 计算单行名称的"命中窗口"。
 *
 * 单行、固定行高时，名称超长用尾部省略会把命中词吃掉（命中词常在名称尾部）。
 * 这里改为：优先保住命中片段，再把剩余宽度分给前后上下文，被截掉的一侧才画 `…`。
 *
 * 返回 null 表示不需要裁切，交给 CSS 的普通省略：
 * - 没有搜索词、名称放得下、名称里找不到搜索词；
 * - 命中片段本身长到放不下——硬切只会让两边都不完整。
 *
 * @param {string} text 展示名（不含动词前缀）
 * @param {string} query 搜索词
 * @param {number} available 可用宽度（px）
 * @param {(text: string) => number} measure 文本宽度测量函数
 * @returns {{ start: number, end: number, lead: boolean, trail: boolean } | null}
 */
export function buildNameWindow(text, query, available, measure) {
  const value = String(text ?? "");
  const needle = normalizeSearchQuery(query);
  if (!value || !needle || !(available > 0) || typeof measure !== "function") return null;
  if (measure(value) <= available) return null;

  const at = value.toLowerCase().indexOf(needle);
  if (at < 0) return null;
  const matchEnd = at + needle.length;
  const ellipsisWidth = measure("…");
  const matchWidth = measure(value.slice(at, matchEnd));
  if (matchWidth + ellipsisWidth > available) return null;

  let start = at;
  let stop = matchEnd;
  let lead = start > 0;
  let trail = stop < value.length;
  // 先扣掉首尾省略号，剩下的宽度才是能展示的上下文。
  let spare = available - matchWidth - (lead ? ellipsisWidth : 0) - (trail ? ellipsisWidth : 0);

  /*
   * 左右交替各扩一个字符：命中在中间时上下文自然均分；命中贴着一端时，
   * 只有另一端能扩，额度不会被空着。两侧都扩不动时停下（idle 累计两次）。
   */
  let side = "left";
  let idle = 0;
  while (idle < 2) {
    let grew = false;
    if (side === "left" && start > 0) {
      const width = measure(value[start - 1]);
      if (width <= spare) {
        spare -= width;
        start -= 1;
        grew = true;
      }
    } else if (side === "right" && stop < value.length) {
      const width = measure(value[stop]);
      if (width <= spare) {
        spare -= width;
        stop += 1;
        grew = true;
      }
    }

    if (grew) {
      idle = 0;
      // 扩到边界后那一侧不再需要省略号，把省下的宽度还给另一侧继续扩。
      if (start === 0 && lead) {
        lead = false;
        spare += ellipsisWidth;
      }
      if (stop === value.length && trail) {
        trail = false;
        spare += ellipsisWidth;
      }
    } else {
      idle += 1;
    }
    side = side === "left" ? "right" : "left";
  }

  return { start, end: stop, lead, trail };
}

/**
 * 历史记录行的标题。
 *
 * 历史条目没有自定义名称，摘要形如「GET /hello」或「service/Method」：
 * - HTTP 去掉开头的动词，方式由彩色标签呈现，避免同一信息出现两次。
 * - gRPC 保留完整「service/Method」，因为不再单独显示方法标签。
 */
export function historyTitle(item) {
  const summary = String(item?.summary || "").trim();
  if (!summary || item?.protocol === "grpc") return summary;
  const method = entryMethod(item);
  if (!method) return summary;
  const prefix = `${method} `;
  return summary.toUpperCase().startsWith(prefix.toUpperCase()) ? summary.slice(prefix.length) : summary;
}

/** 保存对话框里的建议名称。 */
export function suggestName(payload, untitled) {
  if (payload.protocol === "ws") {
    const raw = String(payload.ws?.url || "").trim();
    if (!raw) return untitled;
    try {
      const parsed = new URL(raw);
      return `${parsed.host}${parsed.pathname || "/"}`;
    } catch {
      return truncate(raw, 48);
    }
  }
  if (payload.protocol === "grpc") {
    const grpc = payload.grpc || {};
    if (grpc.service && grpc.method) return `${grpc.service}/${grpc.method}`;
    return grpc.target || untitled;
  }
  const http = payload.http || {};
  try {
    const parsed = new URL(http.url);
    return `${http.method || "GET"} ${parsed.pathname || "/"}`;
  } catch {
    return truncate(http.url || `${http.method || "GET"} request`, 48);
  }
}

/**
 * 从 URL 里猜一个下载文件名，只用于 start 返回之前的占位显示。
 *
 * 真正的文件名以 `http/download/start` 返回的 fileName（来自 Content-Disposition）为准；
 * 这里猜不出来就返回空串，由界面回落到"下载中"。
 */
export function fileNameFromUrl(value) {
  try {
    const parsed = new URL(String(value || ""));
    const segment = parsed.pathname.split("/").filter(Boolean).pop() || "";
    if (!segment) return "";
    try {
      return decodeURIComponent(segment);
    } catch {
      return segment;
    }
  } catch {
    return "";
  }
}

/**
 * 把后端返回的错误映射成人话提示。
 *
 * 后端已经在 error.data.kind 里给出了分类，优先用它；没有 data 时退回关键词匹配，
 * 以兼容旧版本 sidecar。
 */
export function describeErrorKind(error) {
  const kind = error?.data?.kind;
  if (typeof kind === "string" && kind) return kind;
  const text = String(error?.message || error || "").toLowerCase();
  if (!text) return "";
  if (text.includes("canceled") || text.includes("cancelled")) return "canceled";
  if (text.includes("too many redirects") || text.includes("stopped after")) return "tooManyRedirects";
  if (text.includes("timed out") || text.includes("timeout") || text.includes("deadline")) return "timeout";
  if (text.includes("certificate") || text.includes("x509") || text.includes("tls") || text.includes("handshake")) return "tls";
  if (text.includes("reflection")) return "reflection";
  if (text.includes("no such host") || text.includes("dns") || text.includes("resolve host")) return "dns";
  if (text.includes("unauthenticated") || text.includes("permission")) return "auth";
  if (text.includes("connection refused") || text.includes("unavailable") || text.includes("cannot connect") || text.includes("connection")) return "connection";
  return "";
}

/** 错误分类到文案键的映射，与 i18n 词典保持一致。 */
export const ERROR_HINT_KEYS = {
  canceled: "hintCanceled",
  timeout: "hintTimeout",
  tls: "hintTls",
  reflection: "hintReflection",
  dns: "hintDns",
  connection: "hintConnect",
  auth: "hintAuth",
  proto: "hintProto",
  // WebSocket 协议层面的拒绝/违例（非 101、帧非法、消息超限），与 .proto 编译失败区分开。
  protocol: "hintProtocol",
  // 下载专用的分类：非 2xx 由 download/start 直接 reject，响应体没有保存。
  status: "hintStatus",
  // 重定向次数超过上限：不是网络故障，提示要指向"调高上限或关掉跟随"。
  tooManyRedirects: "hintTooManyRedirects",
};

export function errorMessage(error, fallback) {
  if (!error) return fallback;
  if (typeof error === "string") return error;
  return error.message || String(error);
}
