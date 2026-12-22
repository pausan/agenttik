import test from "node:test";
import assert from "node:assert/strict";
import { fillParagraph, largeFile, lineCount } from "./file-editor.js";

test("large editor thresholds include short files with many lines", () => {
  assert.equal(lineCount(""), 1);
  assert.equal(lineCount("a\n\n"), 3);
  assert.equal(largeFile("a\n".repeat(9998)), false);
  assert.equal(largeFile("a\n".repeat(9999)), true);
  assert.equal(largeFile("a".repeat(400_001)), true);
});

const fill = (text, at, width = 20, end = at) => fillParagraph(text, at, end, width);

test("fills the paragraph under the caret and leaves the others", () => {
  const text = "one two\nthree four five six seven\n\nleft alone here";
  const r = fill(text, 2);
  assert.equal(r.text, "one two three four\nfive six seven\n\nleft alone here");
  assert.equal(r.start, 2);
});

test("keeps the caret on the same character", () => {
  const text = "aaa bbb\nccc ddd eee";
  const at = text.indexOf("ddd") + 1;
  const r = fill(text, at, 11);
  assert.equal(r.text, "aaa bbb ccc\nddd eee");
  assert.equal(r.text.slice(r.start, r.start + 2), "dd");
});

test("a caret on a blank line or an already filled paragraph changes nothing", () => {
  assert.equal(fill("a\n\nb", 2), null);
  assert.equal(fill("short line", 0), null);
});

test("keeps comment and quote markers on every line", () => {
  const r = fill("  // alpha beta gamma delta\n  // epsilon", 5, 22);
  assert.equal(r.text, "  // alpha beta gamma\n  // delta epsilon");
  assert.equal(fill("> one two three four", 3, 12).text, "> one two\n> three four");
  // A heading's marker differs from the body under it, so they stay apart.
  assert.equal(fill("# Title\nbody text that wraps", 9, 12).text, "# Title\nbody text\nthat wraps");
});

test("list items stay separate and hang under their text", () => {
  const text = "- first item text\n- second\n  more words here";
  const r = fill(text, text.indexOf("second"), 14);
  assert.equal(r.text, "- first item text\n- second more\n  words here");
  assert.equal(fill("1. alpha beta gamma", 0, 10).text, "1. alpha\n   beta\n   gamma");
});

test("a long word keeps its own line", () => {
  assert.equal(fill("a verylongwordhere b", 0, 8).text, "a\nverylongwordhere\nb");
});

test("a selection fills each paragraph it touches and selects the result", () => {
  const text = "a b c d\n\ne f g h\n\nuntouched x y z";
  const end = text.indexOf("h") + 1;
  const r = fill(text, 0, 3, end);
  assert.equal(r.text, "a b\nc d\n\ne f\ng h\n\nuntouched x y z");
  assert.equal(r.text.slice(r.start, r.end), "a b\nc d\n\ne f\ng h");
});
