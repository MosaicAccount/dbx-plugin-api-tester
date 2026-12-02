/**
 * 接口列表搜索的单元测试。
 *
 * 只测 src/lib/model.js 里的纯函数：匹配口径（按展示名，不含动词前缀）与高亮切段。
 * 不碰 DOM、不碰宿主，用 node --test 直接跑。
 */
import assert from "node:assert/strict";
import test from "node:test";

import {
  buildNameWindow,
  filterSavedIndex,
  savedDisplayName,
  splitHighlight,
} from "../src/lib/model.js";

const ITEMS = [
  { id: "1", name: "GET /users", method: "GET", protocol: "http", folder: "team" },
  { id: "2", name: "Create user", method: "POST", protocol: "http", folder: "" },
  { id: "3", name: "GET /users/{id}", method: "GET", protocol: "http", folder: "team/nested" },
  { id: "4", name: "ListPets", method: "", protocol: "grpc", folder: "" },
];

const ids = (items) => items.map((item) => item.id);

// ---------------------------------------------------------------- 展示名

test("展示名：去掉和请求方式重复的动词前缀", () => {
  assert.equal(savedDisplayName(ITEMS[0]), "/users");
  assert.equal(savedDisplayName({ name: "Create user", method: "POST" }), "Create user");
});

test("展示名：动词和名称前缀不一致时保留原文", () => {
  // 名称写的是 GET、实际方法是 POST，去掉前缀会误导，所以不动。
  assert.equal(savedDisplayName({ name: "GET /users", method: "POST" }), "GET /users");
});

test("展示名：动词就是全部名称时保留原文，不留空行", () => {
  assert.equal(savedDisplayName({ name: "GET", method: "GET" }), "GET");
});

// ---------------------------------------------------------------- 匹配

test("过滤：只有空白的搜索词不生效", () => {
  assert.equal(filterSavedIndex(ITEMS, "   ").length, ITEMS.length);
  assert.equal(filterSavedIndex(ITEMS, "\t\n").length, ITEMS.length);
});

test("过滤：空搜索词原样返回同一个数组，调用方据此判断没有过滤", () => {
  assert.equal(filterSavedIndex(ITEMS, ""), ITEMS);
  assert.equal(filterSavedIndex(ITEMS, " \t "), ITEMS);
  assert.equal(filterSavedIndex(undefined, "").length, 0);
});

test("过滤：按名称子串匹配，大小写不敏感，顺序保持不变", () => {
  assert.deepEqual(ids(filterSavedIndex(ITEMS, "user")), ["1", "2", "3"]);
  assert.deepEqual(ids(filterSavedIndex(ITEMS, "USER")), ["1", "2", "3"]);
  assert.deepEqual(ids(filterSavedIndex(ITEMS, "  pets ")), ["4"]);
});

test("过滤：搜动词不会命中所有该动词的接口（口径是展示名）", () => {
  assert.deepEqual(ids(filterSavedIndex(ITEMS, "get")), []);
});

test("过滤：没有名称的条目不会被空查询以外的条件命中", () => {
  const items = [{ id: "x" }, null];
  assert.deepEqual(ids(filterSavedIndex(items, "a")), []);
  assert.equal(filterSavedIndex(items, "a").length, 0);
});

// ---------------------------------------------------------------- 高亮

test("高亮：没有搜索词时整段返回、不加标记", () => {
  assert.deepEqual(splitHighlight("GET /users", ""), [{ text: "GET /users", hit: false }]);
});

test("高亮：命中片段前后都切开，保留原文大小写", () => {
  assert.deepEqual(splitHighlight("/users", "user"), [
    { text: "/", hit: false },
    { text: "user", hit: true },
    { text: "s", hit: false },
  ]);
  assert.deepEqual(splitHighlight("Users/user", "USER"), [
    { text: "User", hit: true },
    { text: "s/", hit: false },
    { text: "user", hit: true },
  ]);
});

test("高亮：命中恰好在开头或结尾时不产生空片段", () => {
  assert.deepEqual(splitHighlight("user", "user"), [{ text: "user", hit: true }]);
  assert.deepEqual(splitHighlight("user-list", "user"), [
    { text: "user", hit: true },
    { text: "-list", hit: false },
  ]);
});

test("高亮：没有命中或文本为空时退化成整段", () => {
  assert.deepEqual(splitHighlight("abc", "z"), [{ text: "abc", hit: false }]);
  assert.deepEqual(splitHighlight("", "a"), [{ text: "", hit: false }]);
  assert.deepEqual(splitHighlight("a", "abc"), [{ text: "a", hit: false }]);
});

test("高亮：重复出现全部标出，拼回去等于原文", () => {
  const parts = splitHighlight("a-a-a", "a");
  assert.deepEqual(
    parts.map((part) => part.hit),
    [true, false, true, false, true],
  );
  assert.equal(
    parts.map((part) => part.text).join(""),
    "a-a-a",
  );
});

test("高亮：小写化会改变长度时放弃高亮，避免切错位置", () => {
  // "İ".toLowerCase() 是两码点，下标和原文对不上。
  assert.deepEqual(splitHighlight("İstanbul", "i"), [{ text: "İstanbul", hit: false }]);
});

test("高亮：各种输入拼回去都等于原文", () => {
  const cases = [
    ["/users/{id}", "user"],
    ["Users/user", "USER"],
    ["a-a-a", "a"],
    ["abc", "z"],
    ["", "a"],
  ];
  for (const [text, query] of cases) {
    const parts = splitHighlight(text, query);
    assert.equal(
      parts.map((part) => part.text).join(""),
      text,
      `${text} / ${query}`,
    );
    assert.ok(parts.length > 0);
  }
});

// ---------------------------------------------------------------- 命中窗口

/** 按字符估宽：CJK/全角 20px，其余 10px；"…" 也按 10px。 */
const charWidth = (ch) => (/[\u3000-\u9fff\uff00-\uffef]/.test(ch) ? 20 : 10);
const measure = (value) => [...value].reduce((sum, ch) => sum + charWidth(ch), 0);

/** 窗口实际渲染出来的文本（含省略号）宽度。 */
const windowWidth = (text, win) =>
  measure(`${win.lead ? "…" : ""}${text.slice(win.start, win.end)}${win.trail ? "…" : ""}`);

test("命中窗口：名称放得下时不裁切", () => {
  assert.equal(buildNameWindow("刷新token", "token", 100, measure), null);
});

test("命中窗口：没有搜索词或搜索词无命中时不裁切", () => {
  assert.equal(buildNameWindow("获取阿里云语音服务 token", "", 120, measure), null);
  assert.equal(buildNameWindow("获取阿里云语音服务 token", "   ", 120, measure), null);
  assert.equal(buildNameWindow("获取阿里云语音服务 token", "zzz", 120, measure), null);
});

test("命中窗口：命中在结尾时保留前面上下文、只补首部省略号", () => {
  const text = "获取阿里云语音服务 token";
  const win = buildNameWindow(text, "token", 200, measure);
  assert.ok(win, "应当裁切");
  assert.equal(win.lead, true);
  assert.equal(win.trail, false);
  assert.equal(win.start > 0, true);
  assert.equal(win.end, text.length);
  assert.ok(text.slice(win.start, win.end).includes("token"));
  assert.ok(windowWidth(text, win) <= 200, `窗口超出宽度：${windowWidth(text, win)}`);
});

test("命中窗口：命中在开头时只补尾部省略号", () => {
  const text = "refreshToken";
  const win = buildNameWindow(text, "refresh", 80, measure);
  assert.ok(win);
  assert.equal(win.start, 0);
  assert.equal(win.end, "refresh".length);
  assert.equal(win.lead, false);
  assert.equal(win.trail, true);
  assert.ok(windowWidth(text, win) <= 80);
});

test("命中窗口：命中在中间时两侧都可能有省略号", () => {
  const text = "/api/v1/organizations/{id}";
  const win = buildNameWindow(text, "organizations", 200, measure);
  assert.ok(win);
  assert.equal(win.lead, true);
  assert.equal(win.trail, true);
  assert.ok(win.start > 0 && win.end < text.length);
  assert.ok(text.slice(win.start, win.end).includes("organizations"));
  assert.ok(windowWidth(text, win) <= 200);
});

test("命中窗口：多个命中时围绕第一个命中，且大小写不敏感", () => {
  const text = "Token-token";
  const win = buildNameWindow(text, "token", 65, measure);
  assert.ok(win);
  assert.equal(win.start, 0);
  assert.equal(win.end, "Token".length);
  assert.equal(win.lead, false);
  assert.equal(win.trail, true);
  assert.equal(text.slice(win.start, win.end), "Token");
});

test("命中窗口：命中片段本身放不下时退回 CSS 省略", () => {
  const text = "很长的接口名称实在是太长了";
  assert.equal(buildNameWindow(text, text.slice(0, 6), 80, measure), null);
});

test("命中窗口：宽度预算始终被满足，命中片段始终完整", () => {
  const text = "获取阿里云语音服务 token";
  const query = "token";
  const at = text.indexOf(query);
  for (const available of [90, 110, 130, 160, 190, 220]) {
    const win = buildNameWindow(text, query, available, measure);
    if (!win) {
      // 只有放不下或命中词本身超宽时才允许不裁切。
      assert.ok(measure(text) <= available || measure(query) + measure("…") > available);
      continue;
    }
    assert.ok(win.start <= at, `available=${available} 截掉了命中起点`);
    assert.ok(win.end >= at + query.length, `available=${available} 截掉了命中结尾`);
    assert.equal(win.lead, win.start > 0);
    assert.equal(win.trail, win.end < text.length);
    assert.ok(
      windowWidth(text, win) <= available,
      `available=${available} 实际窗口 ${windowWidth(text, win)}`,
    );
  }
});
