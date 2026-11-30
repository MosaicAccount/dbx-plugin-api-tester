/**
 * 键值行 / 表单行「回车追加一行」的判定单测。
 *
 * 重点是输入法组合态：确认上屏的 Enter 不能被当成追加行，否则焦点会被挪到新行，
 * 输入法稍后到达的上屏文本就落进新行（表现为刚输入的内容跳到新增行）。
 */
import assert from "node:assert/strict";
import test from "node:test";

import { isComposingEnter, shouldAppendRowOnEnter } from "../src/lib/model.js";

const enter = (patch = {}) => ({ key: "Enter", isComposing: false, keyCode: 13, ...patch });

test("输入法确认上屏的 Enter 会被识别出来", () => {
  assert.equal(isComposingEnter(enter({ isComposing: true })), true);
  assert.equal(isComposingEnter(enter({ keyCode: 229 })), true);
  assert.equal(isComposingEnter(enter()), false);
  assert.equal(isComposingEnter(enter({ key: "Tab", isComposing: true })), false);
  assert.equal(isComposingEnter(null), false);
});

test("最后一行的 Enter 追加一行", () => {
  assert.equal(shouldAppendRowOnEnter(enter(), 0, 1), true);
  assert.equal(shouldAppendRowOnEnter(enter(), 2, 3), true);
});

test("非最后一行的 Enter 不追加", () => {
  assert.equal(shouldAppendRowOnEnter(enter(), 0, 3), false);
  assert.equal(shouldAppendRowOnEnter(enter(), 1, 3), false);
});

test("输入法组合态的 Enter 不追加（isComposing）", () => {
  assert.equal(shouldAppendRowOnEnter(enter({ isComposing: true }), 0, 1), false);
  assert.equal(shouldAppendRowOnEnter(enter({ isComposing: true }), 2, 3), false);
});

test("输入法组合态的 Enter 不追加（仅 keyCode 229）", () => {
  assert.equal(shouldAppendRowOnEnter(enter({ keyCode: 229 }), 0, 1), false);
});

test("其他按键与空事件不追加", () => {
  assert.equal(shouldAppendRowOnEnter(enter({ key: "Tab" }), 0, 1), false);
  assert.equal(shouldAppendRowOnEnter(enter({ key: "a" }), 0, 1), false);
  assert.equal(shouldAppendRowOnEnter(null, 0, 1), false);
  assert.equal(shouldAppendRowOnEnter(undefined, 0, 1), false);
});
