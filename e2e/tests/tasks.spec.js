import {
  FAKE_MODEL,
  REPO,
  REPO_NAME,
  addProject,
  expect,
  modelButton,
  newTask,
  openProject,
  pickModel,
  sendPrompt,
  sidebar,
  test,
} from "../fixtures.js";

test("a new task asks nothing and opens ready to prompt", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);

  await expect(page.getByRole("tab", { name: "New task" })).toBeVisible();
  await expect(page.getByPlaceholder("Ask the agent…")).toBeEnabled();
  await expect(page.locator('button[type="submit"]')).toBeDisabled();
  await expect(page.getByRole("button", { name: "Stop" })).toBeHidden();
  await expect(page.getByText("idle")).toBeVisible();
  await expect(sidebar(page).getByText("Untitled task")).toBeVisible();
});

test("an empty prompt sends nothing", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);

  await page.getByPlaceholder("Ask the agent…").fill("   ");
  await expect(page.locator('button[type="submit"]')).toBeDisabled();
  await expect(page.getByText("running", { exact: true })).toBeHidden();
  await expect(page.getByText("You", { exact: true })).toHaveCount(0);
});

for (const draft of ["", "   \n\t"]) {
  for (const renamed of [false, true]) {
    test(`archiving deletes an empty task (draft=${JSON.stringify(draft)}, renamed=${renamed})`, async ({ page, agenttik }) => {
      await addProject(page);
      await openProject(page);
      await newTask(page);
      const [session] = await (await page.request.get(`${agenttik.url}/api/sessions`)).json();
      const row = sidebar(page).locator(".task-row").first();
      if (renamed) {
        await row.click({ button: "right" });
        await page.getByRole("menuitem", { name: "Rename task", exact: true }).click();
        await row.getByRole("textbox").fill("Empty renamed task");
        await row.getByRole("textbox").press("Enter");
      }
      await page.getByPlaceholder("Ask the agent…").fill(draft);
      await row.click({ button: "right" });
      await page.getByRole("menuitem", { name: "Archive task", exact: true }).click();
      await expect(row).toHaveCount(0);
      await expect.poll(async () => (await page.request.get(`${agenttik.url}/api/sessions/${session.id}`)).status()).toBe(404);
    });
  }
}

test("model settings only list connected providers and setup keeps subscriptions", async ({ page }) => {
  await page.getByRole("button", { name: "Settings" }).click();
  await page.getByRole("button", { name: "Models" }).click();

  await expect(page.getByRole("group", { name: "System · Claude Code models" })).toHaveCount(0);
  await expect(page.getByRole("group", { name: "System · Codex models" })).toHaveCount(0);
  // The fake provider spawns no CLI, so it is ready regardless of what is
  // installed on the machine running the suite.
  await expect(page.getByRole("group", { name: "System · Fake models" })).toBeVisible();
  await expect(page.getByRole("button", { name: `Hide System · Fake · ${FAKE_MODEL}` })).toBeVisible();
  await expect(page.getByText("ready")).not.toHaveCount(0);
  await page.getByRole("button", { name: "Subscriptions", exact: true }).click();
  await expect(page.getByRole("group", { name: "Claude Code subscriptions" })).toBeVisible();
  await expect(page.getByRole("group", { name: "Codex subscriptions" })).toBeVisible();
});

test("a starred model and effort heads the picker and sets both at once", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await page.getByTitle("Effort", { exact: true }).click();
  await page.getByRole("option", { name: "High", exact: true }).click();
  await page.getByRole("button", { name: `Add to favourites: System · ${FAKE_MODEL} · High` }).click();

  await modelButton(page).click();
  await expect(page.getByRole("option").first()).toContainText(`System · Fake · ${FAKE_MODEL} · High`);
  await page.getByRole("option").first().click();

  // Picking the combination set the effort too.
  await expect(page.getByTitle("Effort")).toContainText("High");
  await expect(page.getByText("high", { exact: true })).not.toHaveCount(0);
});

test("model settings reorder favourites and hide a model from every picker", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);

  await page.getByTitle("Effort", { exact: true }).click();
  await page.getByRole("option", { name: "High", exact: true }).click();
  await page.getByRole("button", { name: `Add to favourites: System · ${FAKE_MODEL} · High` }).click();
  await pickModel(page, "Fake Careful");
  await page.getByRole("button", { name: "Add to favourites: System · Fake Careful · High" }).click();

  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("button", { name: "Models", exact: true }).click();
  const favourites = page.getByRole("group", { name: "Favourite models" });
  const carefulHandle = page.getByRole("button", { name: "Reorder favourite System · Fake Careful · High" });
  const rows = favourites.locator(":scope > div");
  const transfer = await page.evaluateHandle(() => new DataTransfer());
  await carefulHandle.dispatchEvent("dragstart", { dataTransfer: transfer });
  await rows.first().dispatchEvent("dragover", { dataTransfer: transfer });
  await expect(rows.first()).toHaveAttribute("data-drop-position", "before");
  await expect(rows.last()).not.toHaveAttribute("data-drop-position");
  await rows.first().dispatchEvent("drop", { dataTransfer: transfer });
  await carefulHandle.dispatchEvent("dragend", { dataTransfer: transfer });
  await expect(favourites.locator("[data-drop-position]")).toHaveCount(0);
  await expect(rows.first()).toContainText("System · Fake Careful · High");
  await carefulHandle.focus();
  await page.keyboard.press("ArrowDown");
  await expect(rows.last()).toContainText("System · Fake Careful · High");
  await carefulHandle.dragTo(rows.first(), { targetPosition: { x: 50, y: 2 } });
  await expect(favourites.locator(":scope > div").first()).toContainText("System · Fake Careful · High");
  await page.getByRole("button", { name: "Done" }).click();

  await page.reload();
  await modelButton(page).click();
  await expect(page.getByRole("option").first()).toContainText("System · Fake · Fake Careful · High");
  await page.keyboard.press("Escape");

  await page.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByRole("button", { name: "Models", exact: true }).click();
  await page.getByRole("button", { name: "Hide System · Fake · Fake Careful" }).click();
  await page.getByRole("button", { name: "Done" }).click();
  await page.reload();

  // Existing tasks still say what they use, while the hidden row and its
  // favourite no longer appear as choices.
  await expect(modelButton(page)).toContainText("System · Fake Careful");
  await modelButton(page).click();
  await expect(page.getByRole("option", { name: /Fake Careful/ })).toHaveCount(0);
  await expect(page.getByRole("option", { name: /Fake Quick/ }).first()).toBeVisible();
});

test("changing the model updates the badge and the stats", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);

  await pickModel(page, "Fake Quick");
  await expect(page.getByText("fake-quick", { exact: true })).toBeVisible();

  await pickModel(page, "Fake Careful");
  await expect(page.getByText("fake-careful", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Task stats" }).click();
  await expect(page.getByLabel("Task statistics").getByText("fake-careful", { exact: true })).toBeVisible();
});

test("sending a prompt streams a reply and updates the stats", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "fix the flaky queue test");

  await expect(page.getByText("Agent", { exact: true })).toBeVisible();
  await expect(page.getByText("idle")).toBeVisible();

  await page.getByRole("button", { name: "Task stats" }).click();
  const stats = page.getByLabel("Task statistics");
  await expect(stats.getByText("$0.0042")).toBeVisible();
  await expect(stats.getByText("fake-quick", { exact: true })).toBeVisible();
  await expect(stats.locator("dt").nth(0)).toHaveText("Agent time");
  await expect(stats.locator("dt").nth(1)).toHaveText("Started");
  await expect(stats.locator("dt").nth(2)).toHaveText("Last message");
  await expect(stats.locator("dd").nth(2)).not.toHaveText("never");
});

test("a task's title is refined shortly after its first prompt", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "fix the flaky queue test");

  // The first line names it at once; the fake provider's small model replaces
  // that placeholder a beat later, with a reply that still names the prompt.
  // See specs/020-task-titles.md.
  await expect(sidebar(page).getByText("Refined: fix the flaky queue test")).toBeVisible();
});

test("a run of tool calls collapses to its latest and expands on click", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@tool Bash echo hi\n@tool Read a.go\n@tool Read b.go\nAll good.");

  // exact: true throughout — the raw prompt is echoed verbatim in the user's
  // own bubble, which contains each of these as a substring too.
  await expect(page.getByText("All good.", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "3 tool calls" })).toBeVisible();
  await expect(page.getByText("Read b.go", { exact: true })).toBeVisible();
  await expect(page.getByText("Bash echo hi", { exact: true })).toHaveCount(0);

  await page.getByRole("button", { name: "3 tool calls" }).click();
  await expect(page.getByText("Bash echo hi", { exact: true })).toBeVisible();
  await expect(page.getByText("Read a.go", { exact: true })).toBeVisible();
});

test("Stop cancels a running turn without recording an error", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 20000");

  await expect(page.getByText("running", { exact: true })).toBeVisible();
  // exact: true — the sidebar's own "Stop task" button also matches "Stop"
  // as a substring.
  const stop = page.getByRole("button", { name: "Stop", exact: true });
  await expect(stop).toBeVisible();
  await stop.click();

  await expect(stop).toBeHidden();
  await expect(page.getByText("idle")).toBeVisible();
  await expect(page.locator(".text-error")).toHaveCount(0);
});

test("a turn that fails outright keeps its prompt and shows the error", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@error something broke");

  // exact: true — the raw prompt, echoed verbatim in the user's own bubble,
  // contains the same words.
  await expect(page.getByText("something broke", { exact: true })).toBeVisible();
  await expect(page.getByText("You", { exact: true })).toBeVisible();
  await expect(page.getByText("idle")).toBeVisible();
});

test("a provider outage queues the prompt instead of losing it", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@error rate limit reached");

  await expect(page.getByText("waiting", { exact: true })).toBeVisible();
  await expect(page.getByText("Waiting for Fake")).toBeVisible();

  // Scoped to the queued bubble itself: the task is also titled from this
  // same raw prompt, and that sidebar/tab label matches the text too.
  const queuedPrompt = page.getByLabel("Queued prompt");
  await expect(queuedPrompt.getByText("@error rate limit reached")).toBeVisible();
  await expect(queuedPrompt.getByText(/retrying in \d/)).toBeVisible();

  // The failed attempt produced nothing, so it is erased rather than kept as
  // a sent-then-failed turn — see specs/045-provider-outage-retry.md.
  await expect(page.getByText("You", { exact: true })).toHaveCount(0);
});

test("a task cut short by the 5-hour limit waits to go on, and Stop drops that", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  const reset = new Date(Date.now() + 2 * 3600_000).toLocaleTimeString("en-US",
    { hour: "numeric", minute: "2-digit", timeZone: "UTC" });
  await sendPrompt(page, `@tool Read half-done\n@error You've hit your 5-hour limit · resets ${reset} (UTC)`);

  const queued = page.getByLabel("Queued prompt", { exact: true });
  await expect(queued).toContainText("Waiting for Fake");
  await expect(queued.getByText("go on", { exact: true })).toBeVisible();
  await expect(queued).toContainText(/retrying in [12]:\d\d:\d\d/);
  // The work already done stays, with why it stopped.
  await expect(page.getByText("Read half-done", { exact: true })).toBeVisible();
  await expect(page.getByText("waiting", { exact: true })).toBeVisible();

  const row = page.locator(".task-row").first();
  await row.hover();
  await row.getByRole("button", { name: "Stop task", exact: true }).click();
  await expect(queued).toHaveCount(0);
  await expect(page.getByText("go on", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Not processed")).toHaveCount(0);
});

test("a task waiting on background work is told to go on once the provider is back", async ({ page }) => {
  test.setTimeout(75_000);
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@open\n@background start b1 npm run dev\n@error Selected model is at capacity.");

  const queued = page.getByLabel("Queued prompt", { exact: true });
  await expect(queued.getByText("go on", { exact: true })).toBeVisible();
  await expect(page.getByLabel("Agent working")).toContainText("Waiting for 1");
  // Nobody touches it: the clock hands it to the open turn.
  await expect(queued).toHaveCount(0, { timeout: 55_000 });
  await expect(page.getByText("go on", { exact: true })).toHaveCount(2); // yours, and the fake's echo
  await expect(page.getByText("Not processed")).toHaveCount(0);
  await expect(page.getByLabel("Agent working")).toContainText("Waiting for 1");
});

test("a model capacity wait holds the project queue until automatic recovery", async ({ page, agenttik }) => {
  test.setTimeout(65_000);
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  const failure = "Selected model is at capacity. Please try a different model.";
  await sendPrompt(page, `@error ${failure}`);

  await expect(page.getByText("waiting", { exact: true })).toBeVisible();
  const queued = page.getByLabel("Queued prompt", { exact: true });
  await expect(queued).toContainText("Waiting for Fake");
  await expect(queued).toContainText(failure);
  await expect(queued).toContainText(/retrying in 0:[0-3]\d/);
  await expect(page.getByText("You", { exact: true })).toHaveCount(0);

  const [current] = await (await page.request.get(`${agenttik.url}/api/sessions`)).json();
  const other = await (await page.request.post(`${agenttik.url}/api/sessions`, {
    data: { project_id: current.project_id, provider: "fake", model: "fake-careful", title: "Another model" },
  })).json();
  const waiting = await (await page.request.post(`${agenttik.url}/api/sessions/${other.id}/queue`, {
    data: { prompt: "another model's queued task" },
  })).json();
  expect(waiting.queue_count).toBe(1);
  const otherDetail = await (await page.request.get(`${agenttik.url}/api/sessions/${other.id}`)).json();
  expect(otherDetail.turns).toHaveLength(0);

  // Give the fake provider a successful reply for the next attempt. Editing
  // keeps the retry deadline; the real backend clock must start it unaided.
  await queued.getByRole("button", { name: "Edit queued prompt" }).click();
  await queued.getByRole("textbox").fill("capacity recovered");
  await queued.getByRole("button", { name: "Save", exact: true }).click();
  await expect(queued).toContainText(/retrying in/);
  await expect(page.getByLabel("Queued prompt", { exact: true })).toHaveCount(0, { timeout: 50_000 });
  await expect(page.getByText("idle", { exact: true })).toBeVisible();
  await expect(page.getByText("You", { exact: true })).toBeVisible();
  await expect(page.getByText(failure, { exact: true })).toHaveCount(0);
  await expect(page.getByText("Waiting for Fake")).toHaveCount(0);
  await expect.poll(async () => {
    const detail = await (await page.request.get(`${agenttik.url}/api/sessions/${other.id}`)).json();
    return detail.queued.length === 0 && detail.turns.length === 1 && !detail.running;
  }).toBe(true);
});

test("a second prompt queues behind a running turn and runs in order", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 5000");
  await expect(page.getByText("running", { exact: true })).toBeVisible();

  await page.getByPlaceholder("Ask the agent…").fill("second prompt");
  await page.getByRole("button", { name: "More prompt actions" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Enqueue", exact: true }).click();
  await expect(page.getByText("Queued", { exact: true })).toBeVisible();

  // The first turn finishes, the scheduler starts the second one, and it
  // finishes too.
  await expect(page.getByText("idle")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByText("Queued", { exact: true })).toHaveCount(0);
});

/* Send does in one press what Enqueue and then Force send do: it stops the
   turn in the way and runs next, ahead of prompts already waiting. */
test("sending while the agent is busy stops its turn and runs the prompt next", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 60000\nNever said.");
  await expect(page.getByText("running", { exact: true })).toBeVisible();
  await expect(page.getByText("to force send", { exact: true })).toBeVisible();
  const prompt = page.getByPlaceholder("Ask the agent…");
  await prompt.fill("Queued earlier.");
  await prompt.press("Enter");
  await expect(page.getByLabel("Queued prompt", { exact: true })).toHaveCount(1);

  await sendPrompt(page, "@wait 500\nUrgent answer.");
  await expect(prompt).toHaveValue("");
  const text = (value) => page.locator("main").getByText(value, { exact: true });
  await expect(text("Urgent answer.")).toBeVisible();
  await expect(text("Queued earlier.")).toHaveCount(2);
  await expect(page.getByLabel("Queued prompt", { exact: true })).toHaveCount(0);
  await expect(page.getByLabel("Agent working")).toHaveCount(0);
  await expect(text("Never said.")).toHaveCount(0);
  expect(await text("Urgent answer.").evaluate((node, next) =>
    !!(node.compareDocumentPosition(next) & Node.DOCUMENT_POSITION_FOLLOWING),
  await text("Queued earlier.").first().elementHandle())).toBe(true);
  await expect(page.getByText("to send", { exact: true })).toBeVisible();
});

test("deleting a queued prompt keeps the running turn, other prompts and draft", async ({ page, agenttik }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 60000");
  await expect(page.getByText("running", { exact: true })).toBeVisible();

  for (const prompt of ["same queued comment", "same queued comment", "keep this comment"]) {
    await page.getByPlaceholder("Ask the agent…").fill(prompt);
    await page.getByRole("button", { name: "More prompt actions" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Enqueue", exact: true }).click();
  }
  const bubbles = page.getByLabel("Queued prompt", { exact: true });
  await expect(bubbles).toHaveCount(3);
  const [session] = await (await page.request.get(`${agenttik.url}/api/sessions`)).json();
  const detailURL = `${agenttik.url}/api/sessions/${session.id}`;
  const before = await (await page.request.get(detailURL)).json();
  await page.getByPlaceholder("Ask the agent…").fill("My next draft");

  // A rejected deletion must leave the original item available to retry.
  // fail() logs handled errors too; allow only this deliberate failure.
  await page.evaluate(() => {
    const error = console.error.bind(console);
    console.error = (...args) => {
      if (args[0]?.message !== "Deletion unavailable") error(...args);
    };
  });
  const deleteURL = `${detailURL}/queue/${before.queued[1].id}`;
  await page.route(deleteURL, (route) => route.fulfill({
    status: 500, contentType: "application/json", body: JSON.stringify({ error: "Deletion unavailable" }),
  }));
  await bubbles.nth(1).getByRole("button", { name: "Delete queued prompt" }).click();
  await expect(page.getByText("Deletion unavailable", { exact: true })).toBeVisible();
  await expect(bubbles).toHaveCount(3);
  await expect(bubbles.nth(1).getByRole("button", { name: "Delete queued prompt" })).toBeEnabled();
  await page.unroute(deleteURL);

  await bubbles.nth(1).getByRole("button", { name: "Delete queued prompt" }).click();
  await expect(bubbles).toHaveCount(2);
  await expect(page.getByPlaceholder("Ask the agent…")).toHaveValue("My next draft");
  await expect(page.getByPlaceholder("Ask the agent…")).toBeFocused();
  await expect(page.getByText("running", { exact: true })).toBeVisible();
  const after = await (await page.request.get(detailURL)).json();
  expect(after.queued.map((q) => q.id)).toEqual([before.queued[0].id, before.queued[2].id]);
  expect(after.session.queue_count).toBe(2);
  expect(after.messages).toEqual(before.messages);

  await page.reload();
  await expect(bubbles).toHaveCount(2);
  await expect(bubbles.nth(0)).toContainText("same queued comment");
  await expect(bubbles.nth(1)).toContainText("keep this comment");
  await expect(page.getByPlaceholder("Ask the agent…")).toHaveValue("My next draft");
  for (const remaining of [1, 0]) {
    await bubbles.first().getByRole("button", { name: "Delete queued prompt" }).click();
    await expect(bubbles).toHaveCount(remaining);
  }
  await page.getByRole("button", { name: "Stop", exact: true }).click();
  await expect(page.getByText("idle", { exact: true })).toBeVisible();
  const finished = await (await page.request.get(detailURL)).json();
  expect(finished.session.queue_count).toBe(0);
  expect(finished.turns).toHaveLength(1);
  expect(finished.messages.filter((m) => m.role === "user").map((m) => m.content)).toEqual(["@wait 60000"]);
});

test("Stop keeps an unstarted task's text after reload without replacing its draft", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 60000");
  await expect(page.getByText("running", { exact: true })).toBeVisible();

  await newTask(page);
  await pickModel(page);
  const prompt = "Keep every detail of this queued request";
  await page.getByPlaceholder("Ask the agent…").fill(prompt);
  await page.getByRole("button", { name: "More prompt actions" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Enqueue", exact: true }).click();
  await expect(page.getByLabel("Queued prompt").getByText(prompt)).toBeVisible();
  await page.getByPlaceholder("Ask the agent…").fill("An existing draft");

  const row = sidebar(page).locator("[draggable]").filter({ hasText: prompt });
  await row.getByRole("button", { name: "Stop task", exact: true }).click();
  await expect(page.getByLabel("Queued prompt")).toHaveCount(0);
  await expect(page.getByText("You", { exact: true })).toHaveCount(1);
  await expect(page.getByPlaceholder("Ask the agent…")).toHaveValue("An existing draft");
  await page.reload();
  await expect(page.getByText("You", { exact: true })).toHaveCount(1);
  await expect(page.locator(".group.mb-4").getByText(prompt, { exact: true })).toBeVisible();
  await expect(page.getByPlaceholder("Ask the agent…")).toHaveValue("An existing draft");
  await expect(page.getByLabel("Queued prompt")).toHaveCount(0);
});

test("an edited failed prompt can send immediately with a different model", async ({ page, agenttik }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 200\n@error broken");
  await expect(page.getByText("idle", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Edit this prompt" }).click();
  const editor = page.getByRole("form", { name: "Edit prompt" });
  await editor.getByRole("textbox").fill("corrected prompt");
  await editor.getByTitle(/^Change edited prompt model/).click();
  await page.getByRole("option", { name: "Fake Careful" }).click();
  await expect(editor.getByTitle(/^Change edited prompt model/)).toHaveText("System · Fake Careful");
  await editor.getByRole("button", { name: "Send", exact: true }).click();
  await expect(editor).toHaveCount(0);
  await expect(page.getByText("idle", { exact: true })).toBeVisible();
  const [session] = await (await page.request.get(`${agenttik.url}/api/sessions`)).json();
  const detail = await (await page.request.get(`${agenttik.url}/api/sessions/${session.id}`)).json();
  expect(detail.turns.at(-1).model).toBe("fake-careful");
  expect(detail.queued).toHaveLength(0);
  expect(detail.messages.some((m) => m.role === "user" && m.content === "corrected prompt")).toBe(true);
});

for (const state of ["failed", "stopped"]) {
  test(`an edited ${state} prompt can change model and enqueue behind another task`, async ({ page, agenttik }) => {
    await addProject(page);
    await openProject(page);
    await newTask(page);
    await pickModel(page);
    await sendPrompt(page, state === "failed" ? "@wait 200\n@error broken" : "@wait 20000");
    if (state === "stopped") {
      await page.getByRole("button", { name: "Stop", exact: true }).click();
    }
    await expect(page.getByText("idle", { exact: true })).toBeVisible();
    const edit = page.getByRole("button", { name: "Edit this prompt" });
    await expect(edit).toBeEnabled();

    const [session] = await (await page.request.get(`${agenttik.url}/api/sessions`)).json();
    const blocker = await (await page.request.post(`${agenttik.url}/api/sessions`, {
      data: { project_id: session.project_id, provider: "fake", model: "fake-quick", title: "Queue blocker" },
    })).json();
    await page.request.post(`${agenttik.url}/api/sessions/${blocker.id}/messages`, { data: { prompt: "@wait 20000" } });

    await edit.click();
    const editor = page.getByRole("form", { name: "Edit prompt" });
    await editor.getByRole("textbox").fill("corrected prompt");
    await editor.getByTitle(/^Change edited prompt model/).click();
    await page.getByRole("option", { name: "Fake Careful" }).click();
    await expect(editor.getByTitle(/^Change edited prompt model/)).toHaveText("System · Fake Careful");
    await editor.getByRole("button", { name: "Enqueue", exact: true }).click();
    await expect(editor).toHaveCount(0);
    await expect(page.getByLabel("Queued prompt", { exact: true })).toContainText("corrected prompt");
    const detail = await (await page.request.get(`${agenttik.url}/api/sessions/${session.id}`)).json();
    expect(detail.queued).toHaveLength(1);
    expect(detail.queued[0].model).toBe("fake-careful");
    expect(detail.messages).toHaveLength(0);

    await page.request.post(`${agenttik.url}/api/sessions/${blocker.id}/stop`);
    await expect(page.getByLabel("Queued prompt", { exact: true })).toHaveCount(0);
    await expect(page.getByText("idle", { exact: true })).toBeVisible();
    const finished = await (await page.request.get(`${agenttik.url}/api/sessions/${session.id}`)).json();
    expect(finished.turns.at(-1).model).toBe("fake-careful");
    expect(finished.messages.some((m) => m.role === "user" && m.content === "corrected prompt")).toBe(true);
  });
}

test("the subscription allowance bars show the provider's reported usage", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);

  await page.getByRole("button", { name: /Main context.*and subscription usage/ }).click();
  await expect(page.getByText("Fake plan subscription")).toBeVisible();
  await expect(page.getByText("42%")).toBeVisible();
  await expect(page.getByText("7%")).toBeVisible();
});

test("the transcript follows the task, and the prompt bar goes away with it", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);

  await openProject(page);
  await expect(page.getByPlaceholder("Ask the agent…")).toBeHidden();
  await expect(page.getByText("1 open task", { exact: true })).toBeVisible();
});

test("clicking a task in the sidebar leaves the cursor in its prompt box", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);

  // From the project page: there is no prompt bar until the click mounts one,
  // which is the case the focus request has to survive.
  await openProject(page);
  await sidebar(page).getByText("Untitled task").click();

  const prompt = page.getByPlaceholder("Ask the agent…");
  await expect(prompt).toBeFocused();
  await page.keyboard.type("straight into the box");
  await expect(prompt).toHaveValue("straight into the box");
});

test("Ctrl+W closes the active tab, falling back to the project when a task closes", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);

  await page.keyboard.press("Control+w");
  await expect(page.getByPlaceholder("Ask the agent…")).toBeHidden();
  await expect(page.getByRole("heading", { name: REPO_NAME })).toBeVisible();

  await page.keyboard.press("Control+w");
  await expect(page.getByRole("heading", { name: REPO_NAME })).toHaveCount(0);
  await expect(page.getByText("Pick a task, or a project to start one.")).toBeVisible();
});


test("new task choices stay with their project across reloads", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page, "Fake Quick");
  await page.getByTitle("Effort", { exact: true }).click();
  await page.getByRole("option", { name: "High", exact: true }).click();
  await page.getByPlaceholder("Ask the agent…").fill("keep project A task");

  await addProject(page, REPO + "/web");
  await openProject(page, REPO + "/web");
  await newTask(page);
  await pickModel(page, "Fake Careful");
  await page.getByPlaceholder("Ask the agent…").fill("keep project B task");
  await page.reload();
  await expect(modelButton(page)).toContainText("Fake Careful");

  // The first click goes back to the task left in project A, the second to
  // its page.
  await sidebar(page).getByText(REPO, { exact: true }).click();
  await expect(page.getByPlaceholder("Ask the agent…")).toHaveValue("keep project A task");
  await expect(modelButton(page)).toContainText("Fake Quick");
  await sidebar(page).getByText(REPO, { exact: true }).click();
  const created = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/api/sessions"));
  await newTask(page);
  expect((await created).postDataJSON()).toMatchObject({ model: "fake-quick", effort: "high" });
  await expect(modelButton(page)).toContainText("Fake Quick");
});

test("task context menus rename and persist unread without opening the task", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await page.getByPlaceholder("Ask the agent…").fill("Keep this draft");
  const row = sidebar(page).locator(".task-row").first();
  await row.click({ button: "right" });
  await page.getByRole("menuitem", { name: "Mark unread", exact: true }).click();
  await expect(row.locator(".task-title")).toHaveClass(/font-bold/);
  await page.waitForTimeout(3200);
  await expect(row.locator(".task-title")).toHaveClass(/font-bold/);
  await openProject(page);
  await page.reload();
  await expect(row.locator(".task-title")).toHaveClass(/font-bold/);
  await row.click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "Archive task", exact: true })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Stop task", exact: true })).toHaveCount(0);
  await page.getByRole("menuitem", { name: "Mark read", exact: true }).click();
  await expect(row.locator(".task-title")).not.toHaveClass(/font-bold/);
  await expect(page.getByPlaceholder("Ask the agent…")).toBeHidden();
  await row.click({ button: "right" });
  await page.getByRole("menuitem", { name: "Rename task", exact: true }).click();
  await row.getByRole("textbox").fill("Context renamed");
  await row.getByRole("textbox").press("Enter");
  await expect(row.locator(".task-title")).toHaveText("Context renamed");
  await expect(page.locator(".task-row").filter({ hasText: "Context renamed" })).toHaveCount(2);
  const projectRow = page.locator(".task-row").filter({ hasText: "Context renamed" }).last();
  await projectRow.click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "Delete task", exact: true })).toBeVisible();
  await page.getByRole("menuitem", { name: "Archive task", exact: true }).click();
  await expect(row).toHaveCount(0);
  const archivedRow = page.getByRole("region", { name: "Archived tasks" })
    .locator(".task-row").filter({ hasText: "Context renamed" });
  await archivedRow.click({ button: "right" });
  await page.getByRole("menuitem", { name: "Unarchive task", exact: true }).click();
  await expect(row).toBeVisible();
});


test("task menus toggle read without selecting and preserve automatic reading", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  const row = sidebar(page).locator(".task-row").first();
  const title = row.locator(".task-title");
  const menu = async (target, name) => {
    await target.click({ button: "right" });
    await page.getByRole("menuitem", { name, exact: true }).click();
  };

  // A manual unread mark on the current transcript lasts for this visit.
  await menu(row, "Mark unread");
  await expect(title).toHaveClass(/font-bold/);
  await page.waitForTimeout(3200);
  await expect(title).toHaveClass(/font-bold/);
  await menu(row, "Mark read");
  await expect(title).not.toHaveClass(/font-bold/);

  await openProject(page);
  await menu(row, "Mark unread");
  await expect(title).toHaveClass(/font-bold/);
  await expect(page.getByPlaceholder("Ask the agent…")).toBeHidden();
  const projectRow = page.locator(".task-row").last();
  await menu(projectRow, "Mark read");
  await expect(title).not.toHaveClass(/font-bold/);
  await menu(projectRow, "Mark unread");
  await expect(page.getByPlaceholder("Ask the agent…")).toBeHidden();

  await row.locator(".task-select").click();
  await expect(page.getByPlaceholder("Ask the agent…")).toBeVisible();
  await expect(title).toHaveClass(/font-bold/);
  await expect(title).not.toHaveClass(/font-bold/, { timeout: 5000 });
});

test("a result that finishes on the selected task stays unread until the user returns", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  const row = sidebar(page).locator(".task-row").first();
  const title = row.locator(".task-title");
  await sendPrompt(page, "@wait 500\nFinished while watched");
  await expect(title).toHaveClass(/font-bold/);
  await page.waitForTimeout(3200);
  await expect(title).toHaveClass(/font-bold/);
  await openProject(page);
  await row.locator(".task-select").click();
  await expect(title).not.toHaveClass(/font-bold/, { timeout: 5000 });
});

test("a finished result's dot reads it first, then the cycle starts over", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  const row = sidebar(page).locator(".task-row").first();
  const title = row.locator(".task-title");
  await sendPrompt(page, "@wait 500\nFinished while watched");
  await expect(title).toHaveClass(/font-bold/);
  await row.getByRole("button", { name: "Mark read", exact: true }).click();
  await expect(title).not.toHaveClass(/font-bold/);
  await row.getByRole("button", { name: "Mark unread", exact: true }).click();
  await expect(title).toHaveClass(/font-bold/);
  await row.getByRole("button", { name: "Mark star", exact: true }).click();
  await expect(row.locator(".task-flag")).toHaveAttribute("data-flag", "star");
});

test("sidebar tasks left alone for two days are grey and say their age", async ({ page, agenttik }) => {
  await addProject(page);
  const DAY = 24 * 60 * 60 * 1000;
  const ages = { "Ran yesterday": 1.5 * DAY, "Two days old": 2.5 * DAY, "Three months old": 95 * DAY, "Old but queued": 9 * DAY };
  const projects = await (await page.request.get(`${agenttik.url}/api/projects`)).json();
  for (const title of Object.keys(ages)) {
    await page.request.post(`${agenttik.url}/api/sessions`, {
      data: { project_id: projects.at(-1).id, provider: "fake", model: "fake-quick", title },
    });
  }
  await page.route(/\/api\/projects(\?.*)?$/, async (route) => {
    if (route.request().method() !== "GET") return route.continue();
    const response = await route.fetch();
    const list = await response.json();
    for (const task of list.flatMap((p) => p.recent_sessions)) {
      if (task.title in ages) task.last_active_at = Date.now() - ages[task.title];
      if (task.title === "Old but queued") task.queue_count = 1;
    }
    await route.fulfill({ response, json: list });
  });
  await page.reload();

  const row = (title) => sidebar(page).locator(".task-row").filter({ hasText: title });
  const color = (title) => row(title).locator(".task-title").evaluate((el) => getComputedStyle(el).color);
  await expect(row("Two days old").locator(".task-age")).toHaveText("2d");
  await expect(row("Three months old").locator(".task-age")).toHaveText("3mo");
  await expect(row("Ran yesterday").locator(".task-age")).toHaveCount(0);
  await expect(row("Old but queued").locator(".task-age")).toHaveCount(0);
  expect(await color("Two days old")).toBe(await color("Three months old"));
  expect(await color("Two days old")).not.toBe(await color("Ran yesterday"));
  expect(await color("Old but queued")).toBe(await color("Ran yesterday"));
  await expect(row("Old but queued").getByTitle("Stop task")).toBeVisible();

  // The buttons take the label's place under the pointer, and for the keyboard.
  const old = row("Two days old");
  await expect(old.getByTitle("Archive task")).toBeHidden();
  await old.hover();
  await expect(old.getByTitle("Archive task")).toBeVisible();
  await expect(old.getByTitle("Rename task")).toBeVisible();
  await expect(old.locator(".task-age")).toBeHidden();
  await page.mouse.move(800, 400);
  await expect(old.locator(".task-age")).toBeVisible();
  // From the dot, so the row's own button is reached by the keyboard.
  await old.getByRole("button", { name: /^Mark / }).focus();
  await page.keyboard.press("Tab");
  await expect(old.locator(".task-select")).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(old.getByTitle("Rename task")).toBeFocused();
  await expect(old.locator(".task-age")).toBeHidden();
});

test("task dots cycle marks, even while running, and the archive filters by mark", async ({ page }) => {
  await addProject(page);
  await openProject(page);
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "@wait 60000");
  await expect(page.getByText("running", { exact: true })).toBeVisible();
  const row = sidebar(page).locator(".task-row").first();
  const flag = row.locator(".task-flag");
  await expect(flag).toHaveCount(0);
  // A read, unmarked task turns unread first, then the marks follow.
  await row.getByRole("button", { name: "Mark unread", exact: true }).click();
  await expect(row.locator(".task-title")).toHaveClass(/font-bold/);
  const saved = page.waitForRequest((r) => r.method() === "PATCH" && r.postDataJSON()?.flag === "star");
  await row.getByRole("button", { name: "Mark star", exact: true }).click();
  await saved;
  await expect(flag).toHaveAttribute("data-flag", "star");
  await expect(flag).toHaveClass(/flag-pulse/);
  await expect(page.getByPlaceholder("Ask the agent…")).toBeVisible();
  await row.getByRole("button", { name: "Mark warning", exact: true }).click();
  await expect(flag).toHaveAttribute("data-flag", "warn");
  await row.getByRole("button", { name: "Mark danger", exact: true }).click();
  await expect(flag).toHaveAttribute("data-flag", "danger");
  await row.getByRole("button", { name: "Clear mark", exact: true }).click();
  await expect(flag).toHaveCount(0);
  await expect(row.locator(".task-title")).not.toHaveClass(/font-bold/);
  await page.getByRole("button", { name: "Stop", exact: true }).click();
  await expect(page.getByText("idle", { exact: true })).toBeVisible();

  // The right-click menu sets a mark directly; reload shows it was saved.
  await row.click({ button: "right" });
  await page.getByRole("menuitem", { name: "Mark", exact: true }).hover();
  await page.getByRole("menuitemcheckbox", { name: "Warning", exact: true }).click();
  await expect(flag).toHaveAttribute("data-flag", "warn");
  await expect(flag).not.toHaveClass(/flag-pulse/);
  await page.reload();
  await expect(flag).toHaveAttribute("data-flag", "warn");

  // A newer unmarked archived task sorts above the marked one, and an unread
  // mark keeps the bold title. The stopped turn ended while its task
  // was in front, so it is still unread.
  await expect(row.locator(".task-title")).toHaveClass(/font-bold/);
  await row.click({ button: "right" });
  await page.getByRole("menuitem", { name: "Archive task", exact: true }).click();
  await newTask(page);
  await pickModel(page);
  await sendPrompt(page, "second task");
  await expect(page.getByText("idle", { exact: true })).toBeVisible();
  await sidebar(page).locator(".task-row").first().click({ button: "right" });
  await page.getByRole("menuitem", { name: "Archive task", exact: true }).click();
  await openProject(page);
  const archived = page.getByRole("region", { name: "Archived tasks" }).locator(".task-row");
  await expect(archived).toHaveCount(2);
  await expect(archived.first().locator(".task-flag")).toHaveCount(0);
  await expect(archived.last().locator(".task-flag")).toHaveAttribute("data-flag", "warn");
  await expect(archived.last().locator(".task-title")).toHaveClass(/font-bold/);

  // The filter on the title line narrows the list to one mark.
  const filters = page.getByRole("region", { name: "Archived tasks" }).getByRole("tab");
  await filters.filter({ hasText: "Starred" }).click();
  await expect(page.getByText("No archived tasks match.")).toBeVisible();
  await filters.filter({ hasText: "Warning" }).click();
  await expect(archived).toHaveCount(1);
  await expect(archived.locator(".task-flag")).toHaveAttribute("data-flag", "warn");
  await filters.filter({ hasText: "All" }).click();
  await expect(archived).toHaveCount(2);
});
