import test from "node:test";
import assert from "node:assert/strict";
import { coversRead, drawLive, missesProse, replaceTranscript, takeProse } from "./live-prose.js";
import { takeFollowUp } from "./background-tasks.js";

/* A delta says where it ends in its turn's prose; the part before is its
   start. Text is drawn only when it starts where the transcript stops. */
test("a delta past a hole is refused, so the window re-reads", () => {
  let at = { turn_id: 4, end: 0 };
  let step = takeProse(at, 4, 5, "Hello");
  assert.deepEqual(step, { at: { turn_id: 4, end: 5 }, text: "Hello" });
  at = step.at;
  // ", worl" at 5..11 never arrived.
  assert.equal(takeProse(at, 4, 12, "d"), null);
});

test("what the transcript already holds is skipped, and an overlap keeps its new tail", () => {
  const at = { turn_id: 4, end: 10 };
  assert.deepEqual(takeProse(at, 4, 8, "abc"), { at, text: "" });
  assert.deepEqual(takeProse(at, 4, 12, "abcd"), { at: { turn_id: 4, end: 12 }, text: "cd" });
});

test("a new turn starts from nothing and an older one is ignored", () => {
  const at = { turn_id: 4, end: 30 };
  assert.deepEqual(takeProse(at, 5, 3, "Hey"), { at: { turn_id: 5, end: 3 }, text: "Hey" });
  assert.equal(takeProse(at, 5, 6, "you"), null);
  assert.deepEqual(takeProse(at, 3, 40, "old"), { at, text: "" });
  assert.deepEqual(takeProse(null, 1, 2, "Hi"), { at: { turn_id: 1, end: 2 }, text: "Hi" });
});

const T = 7;
const text = (t, end) => ({ turn_id: T, end, event: { type: "text", text: t } });
const tool = (id, subagent = false) => ({ turn_id: T, row_id: id, event: { type: "tool_use", tool: { name: "Read", input: "", subagent } } });
const done = (end) => ({ turn_id: T, end, event: { type: "done" } });
const reply = (content, extra) => ({ role: "assistant", content, ...extra });
const live = { streaming: true };
const read = (messages, end) => ({ messages, turns: [{ id: T }], running: end !== null, prose: end === null ? undefined : { turn_id: T, end } });
const show = (detail) => detail.messages.map((m) => `${m.role}:${m.content.trim()}${m.streaming ? "~" : ""}`);

/* The same events, over a read answered before the tool call and one answered
   after it, give the same transcript. */
test("what streamed while a read was out keeps its order and is drawn once", () => {
  const streamed = [text("lo", 5), tool(2), text("Bye", 8)];
  const before = read([reply("Hel", live)], 3);
  const after = read([reply("Hello", { id: 1 }), { id: 2, role: "tool", content: "Read " }, reply("B", live)], 6);
  for (const r of [before, after]) {
    const detail = {};
    replaceTranscript(detail, r, streamed);
    assert.deepEqual(show(detail), ["assistant:Hello", "tool:Read", "assistant:Bye~"]);
  }
});

test("a finished turn's text is not drawn again, nor taken for a hole", () => {
  const detail = {};
  replaceTranscript(detail, read([reply("Hello", { id: 1 })], null), [text("Hel", 3)]);
  assert.equal(drawLive(detail, text("lo", 5)), true);
  assert.deepEqual(show(detail), ["assistant:Hello"]);
});

test("the end of an earlier reply does not end the one being written", () => {
  for (const end of [5, undefined]) {
    const detail = {};
    replaceTranscript(detail, read([reply("B", live)], 6), [done(end)]);
    assert.deepEqual(show(detail), ["assistant:B~"]);
  }
});

test("a hole is reported until something fills it", () => {
  const detail = { messages: [reply("a", live)], prose: { turn_id: T, end: 1 } };
  const lost = text("d", 4);
  assert.equal(drawLive(detail, lost), false);
  assert.equal(missesProse(detail.prose, [lost]), true);
  assert.equal(coversRead(detail.prose, { turn_id: T, end: 4 }), false);
  replaceTranscript(detail, read([reply("abcd", live)], 4), [lost]);
  assert.equal(missesProse(detail.prose, [lost]), false);
  assert.deepEqual(show(detail), ["assistant:abcd~"]);
});

/* Sent while the agent writes, a prompt waits below the reply, which goes on
   as one bubble, until the agent takes it. */
test("a prompt held by the turn does not split the reply being written", () => {
  const detail = { messages: [], prose: undefined };
  drawLive(detail, text("Fixing ", 7));
  detail.messages.push({ role: "user", content: "skip docs" });
  drawLive(detail, text("tests", 12));
  drawLive(detail, tool(3, true));
  takeFollowUp(detail.messages, { id: 4, role: "user", content: "skip docs" }, 0, true);
  drawLive(detail, text(".", 13));
  assert.deepEqual(show(detail), ["tool:Read", "assistant:Fixing tests.~", "user:skip docs"]);
  drawLive(detail, tool(5));
  drawLive(detail, { turn_id: T, replaces: 4, message: { id: 6, turn_id: T, role: "user", content: "skip docs" }, event: { type: "follow_up" } });
  drawLive(detail, text("Skipped", 20));
  assert.deepEqual(show(detail), ["tool:Read", "assistant:Fixing tests.", "tool:Read", "user:skip docs", "assistant:Skipped~"]);
});
