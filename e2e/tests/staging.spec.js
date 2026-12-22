import { execFileSync } from "node:child_process";
import { mkdtemp, writeFile, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { addProject, openProject, newTask, inspector, sidebar, test, expect } from "../fixtures.js";

test("changes lists preserve whitespace-only edits and staged edits with an empty working-tree diff", async ({ page }) => {
  const root = await mkdtemp(join(tmpdir(), "staging-whitespace-"));
  const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8" });
  try {
    git("init", "-q");
    git("config", "core.autocrlf", "false");
    await writeFile(join(root, ".gitattributes"), "*.txt -text\n");
    for (const name of ["endings.txt", "spaces.txt", "partial.txt"]) {
      await writeFile(join(root, name), "original text\n");
    }
    git("add", ".");
    git("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "Initial");
    await writeFile(join(root, "endings.txt"), "original text\r\n");
    await writeFile(join(root, "spaces.txt"), "original  text \n");
    await writeFile(join(root, "partial.txt"), "staged text\n");
    git("add", ".");
    await writeFile(join(root, "partial.txt"), "original text\n");
    expect(git("diff", "--cached", "-w", "--", "endings.txt", "spaces.txt")).toBe("");
    expect(git("diff", "HEAD", "--", "partial.txt")).toBe("");

    await addProject(page, root);
    await openProject(page, root);
    await newTask(page);
    const pane = inspector(page);
    await expect(pane.getByRole("button", { name: /^Staged/ })).toHaveText("Staged 3");
    for (const name of ["endings.txt", "spaces.txt", "partial.txt"]) {
      await expect(pane.getByRole("button", { name: `Unstage ${name}`, exact: true })).toBeVisible();
    }
    await expect(pane.getByRole("button", { name: "Stage partial.txt", exact: true })).toBeVisible();
    await pane.getByRole("button", { name: "Unstage all files", exact: true }).click();
    await expect(pane.getByText("No staged files.")).toBeVisible();
    for (const name of ["endings.txt", "spaces.txt"]) {
      await expect(pane.getByRole("button", { name: `Stage ${name}`, exact: true })).toBeVisible();
    }
    await expect(pane.getByRole("button", { name: "Stage partial.txt", exact: true })).toBeHidden();
    git("add", ".");
    for (const name of ["endings.txt", "spaces.txt"]) {
      await expect(pane.getByRole("button", { name: `Unstage ${name}`, exact: true })).toBeVisible();
    }
    await expect(pane.getByText("No edited files.")).toBeVisible();
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("stage, unstage and commit through the inline resizable composer", async ({ page }) => {
  const root = await mkdtemp(join(tmpdir(), "staging-"));
  const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8" });
  try {
    git("init", "-q", "-b", "feature/commit-composer");
    git("config", "user.name", "Test");
    git("config", "user.email", "test@example.com");
    await writeFile(join(root, "new.txt"), "new file\n");
    await addProject(page, root);
    await openProject(page, root);
    await newTask(page);
    const pane = inspector(page);
    await pane.getByRole("button", { name: "Stage new.txt", exact: true }).click();
    await expect(pane.getByRole("button", { name: "Unstage new.txt", exact: true })).toBeVisible();
    await pane.getByRole("button", { name: /^Staged/ }).click();
    await expect(pane.getByRole("button", { name: "Unstage new.txt", exact: true })).toBeHidden();
    await pane.getByRole("button", { name: /^Staged/ }).click();
    await pane.getByRole("button", { name: "Unstage new.txt", exact: true }).click();
    await expect(pane.getByRole("button", { name: "Stage new.txt", exact: true })).toBeVisible();
    await pane.getByRole("button", { name: "Stage all files", exact: true }).click();
    await expect(pane.getByRole("button", { name: "Unstage new.txt", exact: true })).toBeVisible();
    const field = pane.getByRole("textbox", { name: "Commit message" });
    const commit = pane.getByRole("button", { name: "Commit", exact: true });
    await expect(commit).toBeDisabled();
    await field.click();
    await expect(field).toBeFocused();
    await expect(page.getByRole("dialog")).toBeHidden();
    const box = await field.boundingBox();
    const branch = pane.getByLabel("Current branch", { exact: true });
    await expect(branch).toHaveText("feature/commit-composer");
    await expect(branch).toHaveAttribute("title", "feature/commit-composer");
    await expect(commit).toHaveText("Commit");
    const branchBox = await branch.boundingBox();
    const buttonBox = await commit.boundingBox();
    expect(branchBox.x).toBeCloseTo(box.x, 0);
    expect(branchBox.y).toBeGreaterThanOrEqual(box.y + box.height);
    expect(branchBox.y + branchBox.height / 2).toBeCloseTo(buttonBox.y + buttonBox.height / 2, 0);
    const stagedBox = await pane.getByRole("button", { name: /^Staged/ }).boundingBox();
    expect(buttonBox.x + buttonBox.width).toBeCloseTo(box.x + box.width, 0);
    expect(buttonBox.y).toBeGreaterThanOrEqual(box.y + box.height);
    expect(buttonBox.y).toBeLessThan(stagedBox.y);
    expect(box.y + box.height).toBeLessThan(stagedBox.y);
    await expect(field).toHaveCSS("resize", "vertical");
    await page.mouse.move(box.x + box.width - 3, box.y + box.height - 3);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width - 3, box.y + box.height + 50, { steps: 5 });
    await page.mouse.up();
    expect((await field.boundingBox()).height).toBeGreaterThan(box.height + 30);
    const generate = pane.getByRole("button", { name: "Generate commit message", exact: true });
    await expect(generate).toHaveAttribute("title", /Does not commit/);
    await expect(commit).toHaveAttribute("title", "Commit staged changes with this message");
    expect((await generate.boundingBox()).x).toBeLessThan((await commit.boundingBox()).x);
    await field.fill("Old draft");
    await page.route("**/api/projects/*/commit-message?*", (route) => route.fulfill({
      json: { message: "Add new file" },
    }), { times: 1 });
    await generate.click();
    await expect(field).toHaveValue("Add new file");
    await page.reload();
    await expect(field).toHaveValue("Add new file");
    expect(git("diff", "--cached", "--name-only").trim()).toBe("new.txt");
    expect(() => git("rev-parse", "--verify", "HEAD")).toThrow();
    await page.route("**/api/projects/*/commit-message?*", (route) => route.fulfill({
      status: 400, json: { error: "Could not generate message" },
    }), { times: 1 });
    await generate.click();
    await expect(pane.getByRole("alert")).toHaveText("Could not generate message");
    await expect(field).toHaveValue("Add new file");
    await page.route("**/api/projects/*/commit?*", (route) => route.fulfill({
      status: 400, json: { error: "Commit hook rejected the message" },
    }), { times: 1 });
    await commit.click();
    await expect(pane.getByRole("alert")).toHaveText("Commit hook rejected the message");
    await expect(field).toHaveValue("Add new file");
    await commit.click();
    await expect(field).toHaveValue("");
    await expect(pane.getByText("No staged files.")).toBeVisible();
    await page.reload();
    await expect(field).toHaveValue("");
    expect(git("log", "-1", "--format=%s").trim()).toBe("Add new file");
    expect(git("status", "--porcelain")).toBe("");
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});


for (const surface of ["Changes", "Tree", "Changes button", "Staged button"]) test(`${surface} reverts a changed file only after confirmation`, async ({ page }) => {
  const root = await mkdtemp(join(tmpdir(), "revert-"));
  const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8" });
  try {
    git("init", "-q");
    git("config", "user.name", "Test");
    git("config", "user.email", "test@example.com");
    await writeFile(join(root, "file.txt"), "original\n");
    git("add", ".");
    git("commit", "-m", "Initial");
    await writeFile(join(root, "file.txt"), "changed\n");
    await addProject(page, root);
    await openProject(page, root);
    await newTask(page);
    const pane = inspector(page);
    let row = pane.locator("button[data-path='file.txt']");
    if (surface === "Tree") {
      await row.click({ button: "right" });
      await page.getByRole("menuitem", { name: "Show in tree", exact: true }).click();
      row = sidebar(page).getByRole("button", { name: "file.txt", exact: true });
    }
    if (surface === "Staged button") {
      await pane.getByRole("button", { name: "Stage file.txt", exact: true }).click();
      await expect(pane.getByRole("button", { name: "Unstage file.txt", exact: true })).toBeVisible();
    }
    if (surface.endsWith("button")) {
      // The row button asks on itself: red after one click, reverts on two.
      const revert = pane.getByRole("button", { name: "Revert changes to file.txt", exact: true });
      const armed = pane.getByRole("button", { name: "Click again to revert file.txt", exact: true });
      await expect(revert).toHaveAttribute("title", "Revert changes to file.txt");
      await revert.click();
      await expect(armed).toBeVisible();
      await expect(pane.getByRole("tooltip")).toHaveText("Click again to confirm");
      // A click anywhere else, even on the same file's row, stands it down.
      await row.click();
      await expect(armed).toHaveCount(0);
      await revert.click();
      expect(await readFile(join(root, "file.txt"), "utf8")).toBe("changed\n");
      await armed.click();
    } else {
      const askRevert = async () => {
        await row.click({ button: "right" });
        await page.getByRole("menuitem", { name: "Revert changes" }).click();
      };
      await askRevert();
      const dialog = page.getByRole("dialog", { name: "Revert changes" });
      await expect(dialog).toBeVisible();
      await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
      expect(await readFile(join(root, "file.txt"), "utf8")).toBe("changed\n");
      await askRevert();
      await dialog.getByRole("button", { name: "Revert", exact: true }).click();
      await expect(dialog).toBeHidden();
    }
    // With the file staged, "No edited files." shows before the revert too.
    await expect(pane.locator("button[data-path='file.txt']")).toHaveCount(0);
    await expect(pane.getByText("No edited files.")).toBeVisible();
    expect(await readFile(join(root, "file.txt"), "utf8")).toBe("original\n");
    expect(git("status", "--porcelain")).toBe("");
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("a staged row opens the staged diff and a changes row what is not staged yet", async ({ page }) => {
  const root = await mkdtemp(join(tmpdir(), "staging-sides-"));
  const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8" });
  try {
    git("init", "-q");
    await writeFile(join(root, "f.txt"), "first line\n");
    git("add", ".");
    git("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "Initial");
    await writeFile(join(root, "f.txt"), "staged line\n");
    git("add", ".");
    await writeFile(join(root, "f.txt"), "working line\n");

    await addProject(page, root);
    await openProject(page, root);
    await newTask(page);
    const pane = inspector(page);
    const main = page.getByRole("main");
    const rows = pane.locator('button[data-path="f.txt"]');
    await expect(rows).toHaveCount(2);
    await rows.first().click();
    await expect(main.locator("pre")).toContainText("+staged line");
    await expect(main.locator("pre")).toContainText("-first line");
    await expect(main.locator("pre")).not.toContainText("working line");
    await rows.last().click();
    await expect(main.locator("pre")).toContainText("+working line");
    await expect(main.locator("pre")).toContainText("-staged line");
    await expect(main.locator("pre")).not.toContainText("first line");

  } finally {
    await rm(root, { recursive: true, force: true });
  }
});
