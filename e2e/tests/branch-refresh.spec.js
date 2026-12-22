import { execFileSync } from "node:child_process";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { addProject, openProject, newTask, inspector, test, expect } from "../fixtures.js";

test("commits follows branch switches outside the UI without working-tree changes", async ({ page }) => {
  const root = await mkdtemp(join(tmpdir(), "branch-refresh-"));
  const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8" });
  try {
    git("init", "-q", "-b", "main");
    git("config", "user.name", "Test");
    git("config", "user.email", "test@example.com");
    git("commit", "--allow-empty", "-qm", "Initial commit");
    await addProject(page, root);
    await openProject(page, root);
    await newTask(page);
    const pane = inspector(page);
    await pane.getByRole("tab", { name: "Commits" }).click();
    const branch = pane.getByRole("button", { name: "Current branch", exact: true });
    await expect(branch).toContainText("main");

    git("switch", "-qc", "feature/task");
    await expect(branch).toContainText("feature/task");
    await branch.click();
    await expect(page.getByRole("option", { name: "feature/task", exact: true })).toBeVisible();
    await expect(page.getByRole("option", { name: "main", exact: true })).toBeVisible();
    await page.keyboard.press("Escape");

    git("commit", "--allow-empty", "-qm", "Task commit");
    await expect(pane.getByText("Task commit", { exact: true })).toBeVisible();
    git("switch", "-q", "main");
    await expect(branch).toContainText("main");
    await expect(pane.getByText("Task commit", { exact: true })).toBeHidden();
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

for (const [action, refresh, failed] of [["merge", "tree", false], ["rebase", "log", false], ["merge", "changes", true]]) {
  test(`${action} stops spinning after ${failed ? "failure" : "completion"} while ${refresh} refresh waits`, async ({ page }) => {
    const root = await mkdtemp(join(tmpdir(), "branch-completion-"));
    const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8" });
    let releaseOperation, releaseRefresh;
    const operationGate = new Promise((resolve) => { releaseOperation = resolve; });
    const refreshGate = new Promise((resolve) => { releaseRefresh = resolve; });
    let refreshing = false;
    let refreshRequests = 0;
    try {
      git("init", "-q", "-b", "main");
      git("config", "user.name", "Test");
      git("config", "user.email", "test@example.com");
      git("commit", "--allow-empty", "-qm", "Initial commit");
      git("switch", "-qc", "feature");
      git("commit", "--allow-empty", "-qm", "Feature commit");
      await addProject(page, root);
      await openProject(page, root);
      const pane = inspector(page);
      await pane.getByRole("tab", { name: "Commits" }).click();
      await expect(pane.getByRole("button", { name: "Current branch", exact: true })).toContainText("feature");
      await pane.getByText("Merge / rebase", { exact: true }).click();
      if (action === "rebase") {
        await pane.getByRole("combobox", { name: "Branch operation", exact: true }).click();
        await page.getByRole("option", { name: "rebase onto", exact: true }).click();
      }
      await pane.getByRole("button", { name: "Destination branch", exact: true }).click();
      await page.getByRole("option", { name: "main", exact: true }).click();

      await page.route(`**/api/projects/*/${refresh}*`, async (route) => {
        if (refreshing) {
          refreshRequests++;
          await refreshGate;
          if (failed) {
            await route.fulfill({ status: 503, json: { error: "Refresh unavailable" } });
            return;
          }
        }
        await route.continue();
      });
      await page.route(`**/api/projects/*/branches/${action}?*`, async (route) => {
        const response = failed ? null : await route.fetch();
        await operationGate;
        refreshing = true;
        if (failed) await route.fulfill({ status: 400, json: { error: "Merge paused: test failure" } });
        else await route.fulfill({ response });
      });

      const button = pane.getByRole("button", { name: `${action === "merge" ? "Merge" : "Rebase"} & solve conflicts`, exact: true });
      await button.click();
      await expect(button.locator(".animate-spin")).toBeVisible();
      await expect(button).toBeDisabled();
      releaseOperation();
      await expect(pane.getByText(failed ? "Merge paused: test failure" : `${action === "merge" ? "Merge" : "Rebase"} completed.`, { exact: true })).toBeVisible();
      await expect.poll(() => refreshRequests).toBeGreaterThan(0);
      // The operation has answered, but none of the held refreshes have.
      await expect(button.locator(".animate-spin")).toHaveCount(0);
      await expect(pane.getByRole("combobox", { name: "Branch operation", exact: true })).toBeEnabled();
      releaseRefresh();
      if (!failed) {
        await expect(pane.getByRole("button", { name: "Current branch", exact: true })).toContainText(action === "merge" ? "main" : "feature");
        git("merge-base", "--is-ancestor", action === "merge" ? "feature" : "main", action === "merge" ? "main" : "feature");
      }
    } finally {
      releaseOperation();
      releaseRefresh();
      await page.unrouteAll({ behavior: "wait" });
      await rm(root, { recursive: true, force: true });
    }
  });
}

test("switching with conflicting local changes asks first, and cancel keeps the branch", async ({ page }) => {
  const root = await mkdtemp(join(tmpdir(), "branch-switch-conflict-"));
  const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8" });
  const file = join(root, "file.txt");
  try {
    git("init", "-q", "-b", "main");
    git("config", "user.name", "Test");
    git("config", "user.email", "test@example.com");
    await writeFile(file, "base\n");
    git("add", ".");
    git("commit", "-qm", "Base");
    git("switch", "-qc", "feature");
    await writeFile(file, "feature\n");
    git("commit", "-qam", "Feature");
    git("switch", "-q", "main");
    await writeFile(file, "mine\n");
    // The pane opens before its log is in: the picker must follow the
    // repository's branch even when it started without one.
    await page.route(/\/api\/projects\/[^/]+\/log\?/, async (route) => {
      await new Promise((resolve) => setTimeout(resolve, 1000));
      await route.continue();
    }, { times: 1 });
    await addProject(page, root);
    await openProject(page, root);
    const pane = inspector(page);
    await pane.getByRole("tab", { name: "Commits" }).click();
    const branch = pane.getByRole("button", { name: "Current branch", exact: true });
    const dialog = page.getByRole("dialog", { name: "Local changes conflict", exact: true });
    const choose = async () => {
      await branch.click();
      await page.getByRole("option", { name: "feature", exact: true }).click();
      await expect(dialog.getByRole("listitem")).toHaveText(["file.txt"]);
    };
    await choose();
    await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(dialog).toBeHidden();
    await expect(branch).toContainText("main");
    expect(git("status", "--porcelain")).toBe(" M file.txt\n");
    expect(git("stash", "list")).toBe("");
    expect(await readFile(file, "utf8")).toBe("mine\n");

    // Only the model's answer is simulated.
    let release;
    const gate = new Promise((resolve) => { release = resolve; });
    let body;
    await choose();
    await page.route("**/api/projects/*/branches/switch?*", async (route) => {
      body = route.request().postDataJSON();
      await gate;
      await route.fulfill({ json: { message: "Switched to feature. AI solved conflicts in file.txt." } });
    });
    await dialog.getByRole("button", { name: "Switch & solve conflicts", exact: true }).click();
    await expect(dialog).toBeHidden();
    await expect(pane.getByRole("status")).toContainText("Switching to feature and solving conflicts…");
    await expect(branch).toBeDisabled();
    release();
    await expect(pane.getByRole("status")).toHaveText("Switched to feature. AI solved conflicts in file.txt.");
    await expect(branch).toBeEnabled();
    expect(body).toEqual({ branch: "feature", resolve: true });

    await page.unrouteAll({ behavior: "wait" });
    await writeFile(file, "base\n");
    await writeFile(join(root, "notes.txt"), "mine\n");
    await branch.click();
    await page.getByRole("option", { name: "feature", exact: true }).click();
    await expect(branch).toContainText("feature");
    await expect(dialog).toBeHidden();
  } finally {
    await page.unrouteAll({ behavior: "wait" });
    await rm(root, { recursive: true, force: true });
  }
});
