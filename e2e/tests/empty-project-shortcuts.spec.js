import { REPO, addProject, expect, test } from "../fixtures.js";

for (const shortcut of ["Control+n", "Control+t"]) {
  test(`${shortcut} starts a task immediately after adding the first project`, async ({ page, agenttik }) => {
    await addProject(page);
    await expect(page.getByRole("button", { name: "New task", exact: true }).first()).toBeVisible();

    await page.keyboard.press(shortcut);

    await expect(page.getByPlaceholder("Ask the agent…")).toBeVisible();
    await expect(page.getByText("Something went wrong", { exact: true })).toHaveCount(0);
    const projects = await (await page.request.get(`${agenttik.url}/api/projects`)).json();
    const sessions = await (await page.request.get(`${agenttik.url}/api/sessions`)).json();
    expect(sessions).toHaveLength(1);
    expect(sessions[0].project_id).toBe(projects.find((p) => p.kind !== "orchestrator").id);
  });

  test(`${shortcut} guides users without projects instead of showing an error`, async ({ page, agenttik }) => {
    await expect(page.getByRole("button", { name: "Take the Quick Start Tour", exact: true })).toBeVisible();
    const mutations = [];
    page.on("request", (request) => {
      if (request.method() === "POST") mutations.push(request.url());
    });

    await page.keyboard.press(shortcut);

    await expect(page.getByText("No projects yet", { exact: true })).toBeVisible();
    await expect(page.getByText("Add the folder you want to work in from the Projects panel, or take the Quick Start Tour in Settings → Help.", { exact: true })).toBeVisible();
    await expect(page.getByText("Something went wrong", { exact: true })).toHaveCount(0);
    expect(await (await page.request.get(`${agenttik.url}/api/sessions`)).json()).toEqual([]);
    expect(mutations).toEqual([]);
  });
}

test("the first project is selected when a newer read of the list is still out", async ({ page, agenttik }) => {
  const reads = [];
  let holding = true;
  await page.route("**/api/projects", async (route) => {
    if (holding && route.request().method() === "GET") await new Promise((release) => reads.push(release));
    await route.fallback();
  });
  await page.getByRole("button", { name: "Add project" }).click();
  const dialog = page.getByRole("dialog");
  const field = dialog.getByPlaceholder("~/code/myproject");
  await expect(field).toHaveValue(/.+/);
  await field.fill(REPO);
  await dialog.getByRole("button", { name: "Add project", exact: true }).click();
  // One read is the dialog's own, the other answers the server's event.
  await expect.poll(() => reads.length).toBe(2);
  // A change from another window asks for the list once more.
  await page.request.post(`${agenttik.url}/api/projects`, { data: { path: agenttik.dataDir } });
  await expect.poll(() => reads.length).toBe(3);

  const older = [];
  page.on("response", (response) => {
    if (response.request().method() === "GET" && response.url().endsWith("/api/projects")) older.push(response);
  });
  reads[0]();
  reads[1]();
  await expect.poll(() => older.length).toBe(2);
  await Promise.all(older.map((response) => response.finished()));
  await page.evaluate(() => new Promise((resolve) => setTimeout(resolve)));
  holding = false;
  reads[2]();

  await expect(page.getByRole("button", { name: "New task", exact: true }).first()).toBeVisible();
});
