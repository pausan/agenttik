import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { addProject, expect, openProject, sidebar, test } from "../fixtures.js";

const svg = (color) => `<svg xmlns="http://www.w3.org/2000/svg" width="300" height="200"><rect width="300" height="200" fill="${color}"/></svg>`;

test("an image preview steps through the images of its folder, expanded too", async ({ page }) => {
  const dir = await mkdtemp(join(tmpdir(), "agenttik-image-steps-"));
  try {
    const png = Buffer.from(await page.evaluate(() => {
      const canvas = document.createElement("canvas");
      canvas.width = 1200;
      canvas.height = 700;
      canvas.getContext("2d").fillRect(0, 0, 1200, 700);
      return canvas.toDataURL("image/png").split(",")[1];
    }), "base64");
    await mkdir(join(dir, "img", "deep"), { recursive: true });
    await writeFile(join(dir, "img", "a.png"), png);
    await writeFile(join(dir, "img", "b.svg"), svg("#3c3"));
    await writeFile(join(dir, "img", "c.png"), png);
    await writeFile(join(dir, "img", "notes.md"), "# Notes\n");
    await writeFile(join(dir, "img", "deep", "d.png"), png);
    await writeFile(join(dir, "alone.png"), png);
    await addProject(page, dir);
    await openProject(page, dir);
    const tree = sidebar(page);
    const row = (name) => tree.getByRole("button", { name, exact: true });
    const prev = page.getByRole("button", { name: "Previous image", exact: true });
    const next = page.getByRole("button", { name: "Next image", exact: true });
    const main = page.getByRole("main");
    const fileTabs = page.locator('[data-tab-id^="file:"]');
    const img = page.getByRole("img", { name: "preview", exact: true });
    await tree.getByRole("tab", { name: "Tree" }).click();
    await row("img").click();
    await row("a.png").click();

    // The first image has nothing before it, and the arrows need the pointer.
    await expect(main.getByText("1 / 3", { exact: true })).toBeVisible();
    await expect(prev).toHaveCount(0);
    await expect(next.locator("..")).toHaveCSS("opacity", "0");
    await img.hover();
    await expect(next.locator("..")).toHaveCSS("opacity", "1");

    // Pointing at an arrow shows the image it leads to, an SVG included.
    await next.hover();
    await expect(main.getByText("b.svg", { exact: true })).toBeVisible();
    await expect.poll(() => next.locator("..").locator("img").evaluate((el) => el.naturalWidth)).toBe(300);
    await next.click();
    await expect(main.getByText("2 / 3", { exact: true })).toBeVisible();
    await expect(main.getByText("img/b.svg", { exact: true })).toBeVisible();
    await expect(fileTabs).toHaveCount(1);
    await expect(row("b.svg")).toHaveAttribute("aria-current", "true");

    // The keys work from the Tree row the image was opened with, and stop at the ends.
    await row("a.png").click();
    await expect(main.getByText("1 / 3", { exact: true })).toBeVisible();
    for (const [key, name, position] of [["Right", "b.svg", 2], ["Right", "c.png", 3], ["Right", "c.png", 3], ["Left", "b.svg", 2]]) {
      await page.keyboard.press(`Arrow${key}`);
      await expect(main.getByText(`${position} / 3`, { exact: true })).toBeVisible();
      await expect(row(name)).toBeFocused();
    }

    // A field keeps its arrow keys.
    await tree.getByPlaceholder("Filter files").focus();
    await page.keyboard.press("ArrowRight");
    await expect(main.getByText("2 / 3", { exact: true })).toBeVisible();

    // A tab kept on Edit is reused, on Preview. Both it and the expanded window stay.
    await row("b.svg").dblclick();
    await expect(page.getByRole("tab", { name: "Edit", exact: true })).toHaveAttribute("aria-selected", "true");
    await row("a.png").click();
    await expect(fileTabs).toHaveCount(2);
    await page.getByRole("button", { name: "Expand preview", exact: true }).click();
    await expect(tree).toBeHidden();
    await page.keyboard.press("ArrowRight");
    await expect(main.getByText("2 / 3", { exact: true })).toBeVisible();
    await expect(tree).toBeHidden();
    await img.hover();
    await next.click();
    await expect(main.getByText("3 / 3", { exact: true })).toBeVisible();
    await expect(tree).toBeHidden();
    await page.keyboard.press("Escape");
    await expect(tree).toBeVisible();
    await expect(fileTabs).toHaveCount(2);

    // Any other way to another tab still restores the window.
    await page.getByRole("button", { name: "Expand preview", exact: true }).click();
    await page.keyboard.press("Control+Shift+Tab");
    await expect(tree).toBeVisible();

    // Images in other folders are not steps.
    await row("alone.png").click();
    await expect(img).toBeVisible();
    await img.hover();
    await expect(next).toHaveCount(0);
    await expect(prev).toHaveCount(0);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
