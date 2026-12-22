import test from "node:test";
import assert from "node:assert/strict";
import { taskAge } from "./task-age.js";

const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;
const now = 2000 * DAY;
const age = (ms) => taskAge(now - ms, now);

test("a task from the last 48 hours has no age", () => {
  assert.equal(age(0), "");
  assert.equal(age(DAY), "");
  assert.equal(age(2 * DAY - 1), "");
  // The clock ticks every few minutes, so a task can be newer than it.
  assert.equal(age(-HOUR), "");
});

test("an unknown time has no age", () => {
  assert.equal(taskAge(0, now), "");
  assert.equal(taskAge(undefined, now), "");
});

test("the unit grows with the age", () => {
  assert.equal(age(2 * DAY), "2d");
  assert.equal(age(7 * DAY - 1), "6d");
  assert.equal(age(7 * DAY), "1w");
  assert.equal(age(59 * DAY), "8w");
  assert.equal(age(60 * DAY), "2mo");
  assert.equal(age(364 * DAY), "12mo");
  assert.equal(age(365 * DAY), "1y");
});
