import { execFileSync } from "node:child_process";
import { mkdtemp, mkdir, writeFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { addProject, expect, inspector, newTask, openProject, pickModel, sendPrompt, sidebar, test as base } from "../fixtures.js";

const test = base.extend({
  root: async ({}, use) => {
    const root = await mkdtemp(join(tmpdir(), "agenttik-repos-"));
    try {
      for (const name of ["alpha", "beta"]) {
        const cwd = join(root, name);
        await mkdir(cwd);
        execFileSync("git", ["init", "-q"], { cwd });
        await writeFile(join(cwd, "file.txt"), name);
        execFileSync("git", ["add", "."], { cwd });
        execFileSync("git", ["-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", name + " commit"], { cwd });
      }
      await use(root);
    } finally {
      await rm(root, { recursive: true, force: true });
    }
  },
});

test("the right workspace selects repositories within one project", async ({ page, root }) => {
  await addProject(page, root);
  await openProject(page, root);
  const picker = inspector(page).getByRole("button", { name: "Git repository" });
  await expect(picker).toBeVisible();
  await expect(sidebar(page).getByRole("button", { name: "Git repository" })).toHaveCount(0);
  await inspector(page).getByRole("tab", { name: "Commits" }).click();
  await expect(inspector(page).getByText("alpha commit", { exact: true })).toBeVisible();
  await picker.click();
  await page.getByPlaceholder("Search repositories…").fill("bt");
  await expect(page.getByRole("option", { name: "alpha", exact: true })).toHaveCount(0);
  await page.getByRole("option", { name: "beta", exact: true }).click();
  await expect(inspector(page).getByText("beta commit", { exact: true })).toBeVisible();
  await expect(inspector(page).getByText("alpha commit", { exact: true })).toHaveCount(0);
  await inspector(page).getByText("beta commit", { exact: true }).click();
  await inspector(page).getByRole("button", { name: /beta\/file.txt/ }).click();
  await expect(page.getByRole("tab", { name: /file.txt/ })).toBeVisible();
  await addProject(page, join(root, "alpha"));
  await openProject(page, join(root, "alpha"));
  await expect(picker).toHaveCount(0);
  await inspector(page).getByRole("tab", { name: "Commits" }).click();
  await expect(inspector(page).getByText("alpha commit", { exact: true })).toBeVisible();
});

test("active tasks restore their repository when switching workspaces", async ({ page, root }) => {
  await writeFile(join(root, "alpha", "file.txt"), "alpha change");
  await writeFile(join(root, "beta", "file.txt"), "beta change");
  await addProject(page, root);
  await openProject(page, root);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "first task");
  const first = sidebar(page).getByText("first task");
  await expect(first).toBeVisible();

  await openProject(page, root);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "second task");
  const second = sidebar(page).getByText("second task");
  await expect(second).toBeVisible();

  const workspace = inspector(page);
  const picker = workspace.getByRole("button", { name: "Git repository" });
  const alpha = workspace.getByText("alpha commit", { exact: true });
  const beta = workspace.getByText("beta commit", { exact: true });
  await workspace.getByRole("tab", { name: "Commits" }).click();
  await expect(alpha).toBeVisible();
  await picker.click();
  await page.getByRole("option", { name: "beta", exact: true }).click();
  await expect(beta).toBeVisible();

  let repositoryReads = 0;
  page.on("request", (request) => {
    if (new URL(request.url()).pathname.endsWith("/repositories")) repositoryReads++;
  });
  await first.click();
  await expect(picker).toHaveText("alpha");
  await expect(alpha).toBeVisible();
  await second.click();
  await expect(picker).toHaveText("beta");
  await expect(beta).toBeVisible();
  await workspace.getByRole("tab", { name: "Changed" }).click();
  await expect(workspace.getByRole("button", { name: "Stage beta/file.txt", exact: true })).toBeVisible();
  await expect(workspace.getByRole("button", { name: "Stage alpha/file.txt", exact: true })).toHaveCount(0);
  expect(repositoryReads).toBe(0);

  await addProject(page, join(root, "alpha"));
  await openProject(page, join(root, "alpha"));
  await sidebar(page).getByText(root, { exact: true }).click();
  await workspace.getByRole("tab", { name: "Commits" }).click();
  await expect(picker).toHaveText("beta");
  await expect(beta).toBeVisible();
});
