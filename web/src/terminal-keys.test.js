import { strictEqual } from "node:assert/strict";
import { test } from "node:test";

import { keyBytes, modify, nextModifier } from "./terminal-keys.js";

const none = { ctrl: false, alt: false };

test("arrows follow the cursor-key mode", () => {
  strictEqual(keyBytes("up"), "\x1b[A");
  strictEqual(keyBytes("left"), "\x1b[D");
  strictEqual(keyBytes("up", { appCursor: true }), "\x1bOA");
  strictEqual(keyBytes("right", { appCursor: true }), "\x1bOC");
});

test("modified arrows carry xterm's modifier parameter", () => {
  strictEqual(keyBytes("left", { ctrl: true }), "\x1b[1;5D");
  strictEqual(keyBytes("right", { alt: true }), "\x1b[1;3C");
  strictEqual(keyBytes("up", { ctrl: true, alt: true, appCursor: true }), "\x1b[1;7A");
});

test("esc, tab and symbols", () => {
  strictEqual(keyBytes("esc"), "\x1b");
  strictEqual(keyBytes("tab"), "\t");
  strictEqual(keyBytes("|"), "|");
  strictEqual(keyBytes("~", { alt: true }), "\x1b~");
  strictEqual(keyBytes("/", { ctrl: true }), "/");
});

test("ctrl turns typed characters into controls", () => {
  strictEqual(modify("c", { ctrl: true }), "\x03");
  strictEqual(modify("C", { ctrl: true }), "\x03");
  strictEqual(modify("[", { ctrl: true }), "\x1b");
  strictEqual(modify(" ", { ctrl: true }), "\x00");
  strictEqual(modify("?", { ctrl: true }), "\x7f");
  strictEqual(modify("1", { ctrl: true }), "1");
});

test("only the first character takes the modifiers", () => {
  strictEqual(modify("dw", { ctrl: true }), "\x04w");
  strictEqual(modify("b", { alt: true }), "\x1bb");
  strictEqual(modify("x", { ctrl: true, alt: true }), "\x1b\x18");
});

test("sequences and unmodified input pass through", () => {
  strictEqual(modify("\x1b[A", { ctrl: true }), "\x1b[A");
  strictEqual(modify("\x1b[?1;2c", { ctrl: true, alt: true }), "\x1b[?1;2c");
  strictEqual(modify("abc", none), "abc");
  strictEqual(modify("", { ctrl: true }), "");
});

test("a modifier cycles off, once, locked", () => {
  strictEqual(nextModifier("off"), "once");
  strictEqual(nextModifier("once"), "locked");
  strictEqual(nextModifier("locked"), "off");
});
