import assert from "node:assert/strict";
import { test } from "node:test";
import { allProjects, findProject, rootProject, strongestDot, worktreeFolder, worktreeRows } from "./worktrees.js";
import { branchOptions } from "./branches.js";

const project = (id, extra = {}) => ({ id, recent_sessions: [], schedules: [], ...extra });
const task = { id: "t" };

test("worktrees are found under their project", () => {
  const child = project(3);
  const projects = [project(1), project(2, { worktrees: [child] })];
  assert.deepEqual(allProjects(projects).map((p) => p.id), [1, 2, 3]);
  assert.equal(findProject(projects, 3), child);
  assert.equal(rootProject(projects, 3).id, 2);
  assert.equal(rootProject(projects, 1).id, 1);
  assert.equal(rootProject(projects, 9), undefined);
});

test("a project without worktrees in use keeps its plain task list", () => {
  assert.deepEqual(worktreeRows(project(1), 1), { rows: [], more: 0 });
  // An older server sends neither field; an unused worktree only counts.
  assert.deepEqual(worktreeRows(project(1, { worktrees: [project(2)], worktree_count: 3 }), 1), { rows: [], more: 3 });
});

test("a worktree has a row while it has work or is selected", () => {
  const p = project(1, { worktree_count: 3, worktrees: [
    project(2, { recent_sessions: [task] }), project(3), project(4, { schedules: [{}] }), project(5, { missing: true, recent_sessions: [task] }),
  ] });
  const ids = (active) => worktreeRows(p, active).rows.map((row) => row.id);
  assert.deepEqual(ids(1), [1, 2, 4, 5]);
  assert.deepEqual(ids(3), [1, 2, 3, 4, 5]);
  // The missing folder is not one of the repository's three.
  assert.equal(worktreeRows(p, 1).more, 1);
  assert.equal(worktreeRows(p, 3).more, 0);
});

test("a folder is named after the project and the branch", () => {
  assert.equal(worktreeFolder("/code/shop", "feat/new cart!"), "/code/shop-new-cart");
  assert.equal(worktreeFolder("C:\\code\\shop", "fix"), "C:\\code\\shop-fix");
  assert.equal(worktreeFolder("/code/shop", "../.."), "");
  assert.equal(worktreeFolder("/code/shop", " "), "");
});

test("the strongest dot stands for all", () => {
  assert.equal(strongestDot([null, null]), null);
  assert.equal(strongestDot([null, "paused", "running"]), "running");
  assert.equal(strongestDot(["running", "unread"]), "unread-running");
});

test("the branch picker separates branches that have a worktree", () => {
  const worktrees = [{ branch: "main", path: "/a", own: true }, { branch: "fix", path: "/a-fix" }];
  const groups = branchOptions(["main", "fix", "old"], [], "", worktrees);
  assert.deepEqual(groups.map((group) => group.map((item) => item.label)), [["Has a worktree", "main", "fix"], ["Branches", "old"]]);
  assert.equal(groups[0][2].value, "worktree:/a-fix");
  assert.deepEqual(branchOptions(["main", "fix"], [], "", worktrees.slice(0, 1)).map((group) => group[0].label), ["Local"]);
  assert.deepEqual(branchOptions(["main", "fix"], [], "fi", worktrees).map((group) => group.map((item) => item.label)), [["Has a worktree", "fix"]]);
});
