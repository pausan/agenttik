import test from "node:test";
import assert from "node:assert/strict";
import { takeProse, heldProseEnd } from "./live-prose.js";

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

/* A read taken while deltas were held keeps the local copy whenever those
   deltas already cover what the read brought back. */
test("deltas held while a read was out count toward what the window has", () => {
  const at = { turn_id: 4, end: 100 };
  const held = [
    { turn_id: 4, end: 110, event: { text: "aaaaaaaaaa" } },
    { turn_id: 4, end: 120, event: { text: "aaaaaaaaaa" } },
    { turn_id: 4, end: 130, event: { text: "aaaaaaaaaa" } },
  ];
  // The read only reaches 120, which the held deltas already cover.
  assert.equal(heldProseEnd(at, held, 4), 130);
});

test("a read ahead of even the held deltas is not covered", () => {
  const at = { turn_id: 4, end: 100 };
  const held = [{ turn_id: 4, end: 110, event: { text: "aaaaaaaaaa" } }];
  assert.equal(heldProseEnd(at, held, 4), 110);
});

test("no held deltas falls back to the window's own position", () => {
  assert.equal(heldProseEnd({ turn_id: 4, end: 100 }, [], 4), 100);
  assert.equal(heldProseEnd({ turn_id: 4, end: 100 }, [], 5), 0);
});
