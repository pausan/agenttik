import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { addProject, expect, inspector, newTask, openProject, pickModel, sendPrompt, sidebar, test as base } from "../fixtures.js";

/* A repository on main in a folder of its own, with room beside it for its
   worktrees. */
const test = base.extend({
  repo: async ({}, use) => {
    const base = await realpath(await mkdtemp(join(tmpdir(), "worktrees-")));
    const root = join(base, "app");
    execFileSync("git", ["init", "-q", "-b", "main", root]);
    const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8" }).trim();
    git("config", "user.name", "Test");
    git("config", "user.email", "test@example.com");
    await writeFile(join(root, "a.txt"), "one\n");
    git("add", ".");
    git("commit", "-qm", "Initial commit");
    const add = (name) => {
      const path = join(base, `app-${name}`);
      git("worktree", "add", "-q", "-b", `feat/${name}`, path);
      return path;
    };
    await use({ base, root, git, add });
    await rm(base, { recursive: true, force: true });
  },
});

const rows = (page) => sidebar(page).locator(".sidebar-worktree");
const row = (page, branch) => rows(page).filter({ hasText: branch });
const folder = (page, branch) => sidebar(page).locator("[data-worktree]").filter({ hasText: branch });
const picker = (page) => inspector(page).getByRole("button", { name: "Current branch", exact: true });
const note = (page) => inspector(page).getByRole("status").filter({ hasText: "Looking at" });

async function commits(page) {
  await inspector(page).getByRole("tab", { name: "Commits", exact: true }).click();
}

// Each finished turn ends in a line with its tokens.
const finished = (page, turns) => expect(page.getByText(/ in \/ \d+ out/)).toHaveCount(turns);

async function startWith(page, prompt) {
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, prompt);
  await finished(page, 1);
}

test("one folder looks as it always has, plus a way to add another", async ({ page, repo }) => {
  await addProject(page, repo.root);
  await openProject(page, repo.root);
  await startWith(page, "Hello there");
  await expect(rows(page)).toHaveCount(0);
  await expect(sidebar(page).getByText(/more worktree/)).toHaveCount(0);
  await expect(sidebar(page).getByRole("button", { name: "Add worktree" })).toHaveCount(0);
  await sidebar(page).locator(".task-row").first().click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "Rename task" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: /Move to/ })).toHaveCount(0);
  await page.keyboard.press("Escape");

  await commits(page);
  await expect(picker(page)).toContainText("main");
  await picker(page).click();
  await expect(page.getByText("Has a worktree")).toHaveCount(0);
  await expect(page.getByRole("option")).toHaveText(["main", "New worktree…"]);
});

test("a worktree is looked at, worked in and removed", async ({ page, repo }) => {
  const path = repo.add("login");
  const spare = repo.add("spare");
  await writeFile(join(path, "b.txt"), "new\n");
  await addProject(page, repo.root);
  await openProject(page, repo.root);
  await startWith(page, "Work on main");
  await expect(rows(page)).toHaveCount(0);

  // The line in the sidebar opens the list that names them.
  await sidebar(page).getByRole("button", { name: "2 more worktrees" }).click();
  await page.getByRole("option", { name: /feat\/login/ }).click();
  await expect(note(page)).toContainText(path);
  await expect(note(page)).toContainText(`The open task works in ${repo.root}`);
  await expect(picker(page)).toContainText("feat/login");
  await expect(rows(page)).toHaveCount(0);
  await inspector(page).getByRole("tab", { name: "Changed" }).click();
  await inspector(page).getByText("b.txt").click();
  await expect(page.getByText("+new", { exact: true })).toBeVisible();
  await expect(note(page)).toBeVisible();
  await note(page).getByRole("button", { name: "Back" }).click();
  await expect(note(page)).toBeHidden();
  await expect(inspector(page).getByText("b.txt")).toHaveCount(0);

  // Working there gives it a row, and the project's own folder one too.
  await commits(page);
  await picker(page).click();
  await page.getByRole("option", { name: /feat\/login/ }).click();
  await note(page).getByRole("button", { name: "Work here" }).click();
  await expect(rows(page)).toHaveCount(2);
  await expect(row(page, "feat/login")).toContainText("1 changed");
  await expect(sidebar(page).getByRole("button", { name: "1 more worktree" })).toBeVisible();
  await expect(folder(page, "feat/login").locator(".task-row")).toHaveCount(1);
  await expect(folder(page, "main").locator(".task-row")).toHaveCount(1);
  await expect(inspector(page).getByText(path)).toBeVisible();

  // Folding hides its tasks alone.
  await row(page, "feat/login").getByRole("button", { name: "Collapse tasks" }).click();
  await expect(folder(page, "feat/login").locator(".task-row")).toHaveCount(0);
  await expect(folder(page, "main").locator(".task-row")).toHaveCount(1);

  // Only one with no tasks can be removed; its changes are named first.
  await folder(page, "main").locator(".task-row .task-select").click();
  await commits(page);
  await picker(page).click();
  await page.getByRole("option", { name: /feat\/login/ }).click();
  await expect(note(page).getByRole("button", { name: "Work here" })).toBeVisible();
  await expect(note(page).getByRole("button", { name: "Remove…" })).toHaveCount(0);
  await writeFile(join(spare, "c.txt"), "new\n");
  await picker(page).click();
  await page.getByRole("option", { name: /feat\/spare/ }).click();
  await note(page).getByRole("button", { name: "Remove…" }).click();
  const dialog = page.getByRole("dialog", { name: "Remove this worktree?" });
  await dialog.getByRole("button", { name: "Remove worktree" }).click();
  if (existsSync(spare)) {
    await expect(dialog).toContainText("1 file has uncommitted changes. They will be lost.");
    await dialog.getByRole("button", { name: "Remove worktree" }).click();
  }
  await expect(dialog).toBeHidden();
  expect(existsSync(spare)).toBe(false);
  expect(repo.git("branch", "--list", "feat/spare")).toContain("feat/spare");
  await expect(note(page)).toBeHidden();
  await expect(sidebar(page).getByText(/more worktree/)).toHaveCount(0);
});

test("a new worktree opens on a task of its own and leaves the list with it", async ({ page, repo }) => {
  await addProject(page, repo.root);
  await openProject(page, repo.root);
  await commits(page);
  await picker(page).click();
  await page.getByRole("option", { name: "New worktree…" }).click();
  const dialog = page.getByRole("dialog", { name: "New worktree" });
  await dialog.getByLabel("New branch").fill("feat/signup");
  await expect(dialog.getByLabel("Folder")).toHaveValue(join(repo.base, "app-signup"));
  await expect(dialog.getByRole("button", { name: "Start from" })).toContainText("main");
  await dialog.getByLabel(/Run once/).fill("echo ready > setup.txt");
  await dialog.getByRole("button", { name: "Create worktree" }).click();
  await expect(dialog).toBeHidden();
  await expect(rows(page)).toHaveCount(2);
  // The setup runs in a terminal there, in view.
  await expect(page.getByRole("tab", { name: /^sh \d+$/ })).toBeVisible();
  await expect(row(page, "feat/signup")).toContainText("1 changed");
  await expect(folder(page, "feat/signup").locator(".task-row")).toHaveCount(1);
  expect(existsSync(join(repo.base, "app-signup", "a.txt"))).toBe(true);

  // The same name again is refused where it was typed; the setup was kept.
  await sidebar(page).getByRole("button", { name: "Add worktree" }).click();
  await expect(dialog.getByLabel(/Run once/)).toHaveValue("echo ready > setup.txt");
  await dialog.getByLabel("New branch").fill("feat/signup");
  await dialog.getByRole("button", { name: "Create worktree" }).click();
  await expect(dialog.getByRole("alert")).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();

  await pickModel(page);
  await sendPrompt(page, "Work on signup");
  const task = folder(page, "feat/signup").locator(".task-row");
  await finished(page, 1);
  await task.hover();
  await task.getByRole("button", { name: "Archive task" }).click();
  await sidebar(page).getByText(repo.root).click();
  await expect(rows(page)).toHaveCount(0);
  await expect(sidebar(page).getByRole("button", { name: "1 more worktree" })).toBeVisible();
  expect(existsSync(join(repo.base, "app-signup"))).toBe(true);
});

test("a task moves by menu and by drag, and its conversation goes along", async ({ page, repo }) => {
  const path = repo.add("login");
  await addProject(page, repo.root);
  await openProject(page, repo.root);
  await startWith(page, "Remember the parrot");

  await sidebar(page).locator(".task-row").click({ button: "right" });
  await page.getByRole("menuitem", { name: "Move to" }).hover();
  await page.getByRole("menuitem", { name: /feat\/login/ }).click();
  await expect(page.getByLabel("Task moved")).toContainText(`Moved to ${path}. The conversation continues.`);
  await expect(folder(page, "feat/login").locator(".task-row")).toHaveCount(1);
  await expect(folder(page, "main").locator(".task-row")).toHaveCount(0);
  await expect(page.getByText("Remember the parrot").last()).toBeVisible();
  await expect(inspector(page).getByText(path)).toBeVisible();
  await sendPrompt(page, "And carry on");
  await finished(page, 2);

  // Dropped on the project's own folder, it goes back.
  const from = await folder(page, "feat/login").locator(".task-row").boundingBox();
  const to = await row(page, "main").boundingBox();
  await page.mouse.move(from.x + 80, from.y + from.height / 2);
  await page.mouse.down();
  await page.mouse.move(from.x + 90, from.y + from.height / 2, { steps: 3 });
  await page.mouse.move(to.x + 80, to.y + to.height / 2, { steps: 5 });
  await page.mouse.move(to.x + 81, to.y + to.height / 2);
  await expect(page.locator("[data-drop-into]")).toHaveCount(1);
  await page.mouse.up();
  await expect(page.getByLabel("Task moved")).toHaveCount(2);
  await expect(page.locator("[data-drop-into]")).toHaveCount(0);
  await expect(rows(page)).toHaveCount(0);
  await expect(sidebar(page).locator(".task-row")).toHaveCount(1);
  await expect(page.getByText("And carry on").first()).toBeVisible();
});

test("a task that made a worktree is offered to move there, and a running one stays", async ({ page, repo }) => {
  await addProject(page, repo.root);
  await openProject(page, repo.root);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 1500\nMade app-search for you");
  await expect(page.getByRole("button", { name: "Stop", exact: true })).toBeVisible();
  const path = repo.add("search");
  const offer = page.getByRole("status").filter({ hasText: "This task created" });
  await expect(offer).toContainText("feat/search");
  await offer.getByRole("button", { name: "Move task there" }).click();
  await expect(page.getByLabel("Task moved")).toContainText(path);
  await expect(offer).toBeHidden();
  await expect(rows(page)).toHaveCount(2);

  await sendPrompt(page, "@wait 60000");
  await expect(page.getByRole("button", { name: "Stop", exact: true })).toBeVisible();
  await folder(page, "feat/search").locator(".task-row").click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "Move to (stop the task first)" })).toBeDisabled();
  await page.keyboard.press("Escape");
});

test("Not now puts the offer away for good", async ({ page, repo }) => {
  await addProject(page, repo.root);
  await openProject(page, repo.root);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 1500\nMade app-search for you");
  await expect(page.getByRole("button", { name: "Stop", exact: true })).toBeVisible();
  repo.add("search");
  const offer = page.getByRole("status").filter({ hasText: "This task created" });
  await offer.getByRole("button", { name: "Not now" }).click();
  await expect(offer).toBeHidden();
  await page.reload();
  await expect(page.getByText("Made app-search for you").last()).toBeVisible();
  await expect(sidebar(page).getByRole("button", { name: "1 more worktree" })).toBeVisible();
  await expect(offer).toHaveCount(0);
});

test("on a phone, the line in the sidebar opens the workspace on the branch list", async ({ page, repo }) => {
  repo.add("login");
  await addProject(page, repo.root);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("button", { name: "Projects and tasks" }).click();
  await page.getByRole("button", { name: "1 more worktree" }).click();
  await page.getByRole("option", { name: /feat\/login/ }).click();
  const workspace = page.getByRole("dialog", { name: "Workspace" });
  await expect(workspace.getByRole("status").filter({ hasText: "Looking at" })).toBeVisible();
  await workspace.getByRole("button", { name: "Work here" }).click();
  await expect(workspace).toBeHidden();
  await expect(page.getByPlaceholder("Ask the agent…")).toBeVisible();
});

test("the flat view shows and moves the same worktrees", async ({ page, repo, agenttik }) => {
  const path = repo.add("login");
  await addProject(page, repo.root);
  await openProject(page, repo.root);
  await startWith(page, "Seen from afar");
  await page.request.post(`${agenttik.url}/api/profiles`, { data: { name: "Work" } });
  await page.goto(`${agenttik.url}/?profile=all`);
  await sidebar(page).locator(".task-row .task-select").click();
  await sidebar(page).locator(".task-row").click({ button: "right" });
  await page.getByRole("menuitem", { name: "Move to" }).hover();
  await page.getByRole("menuitem", { name: /feat\/login/ }).click();
  await expect(page.getByLabel("Task moved")).toContainText(path);
  await expect(folder(page, "feat/login").locator(".task-row")).toHaveCount(1);
  await sendPrompt(page, "Still here");
  await finished(page, 2);
  await expect(inspector(page).getByText(path)).toBeVisible();
});

test("a task whose folder was deleted can still move out of it", async ({ page, repo }) => {
  const path = repo.add("login");
  await addProject(page, repo.root);
  await openProject(page, repo.root);
  await startWith(page, "Left behind");
  await sidebar(page).locator(".task-row").click({ button: "right" });
  await page.getByRole("menuitem", { name: "Move to" }).hover();
  await page.getByRole("menuitem", { name: /feat\/login/ }).click();
  await expect(rows(page)).toHaveCount(2);

  await rm(path, { recursive: true });
  await page.reload();
  const lost = rows(page).nth(1);
  await expect(lost.getByTitle(`${path} is no longer there`)).toBeVisible();
  await folder(page, "Left behind").locator(".task-row").click({ button: "right" });
  await page.getByRole("menuitem", { name: "Move to" }).hover();
  await page.getByRole("menuitem", { name: /^main/ }).click();
  await expect(page.getByLabel("Task moved")).toHaveCount(2);
  await expect(rows(page)).toHaveCount(0);
  await sendPrompt(page, "Back home");
  await finished(page, 2);
});
