import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { addProject, expect, openProject, openSettings, sidebar, test } from "../fixtures.js";

const LONG = "word ".repeat(60).trim();

test("the editor numbers its lines and Alt+Q fills a paragraph", async ({ page }) => {
  const dir = await mkdtemp(join(tmpdir(), "agenttik-gutter-"));
  try {
    await writeFile(join(dir, "notes.md"), `# Title\n${LONG}\n\nlast line\n`);
    await addProject(page, dir);
    await openProject(page, dir);
    await sidebar(page).getByRole("tab", { name: "Tree" }).click();
    await sidebar(page).getByRole("button", { name: "notes.md", exact: true }).click();
    const editor = page.getByRole("textbox", { name: "notes.md", exact: true });
    await expect(editor).toBeVisible();

    // One number per line, each level with its own line's first row, so the
    // wrapped second line leaves its continuation rows unnumbered.
    const rows = () => page.locator(".editor pre code > span").evaluateAll((spans) =>
      spans.map((span) => {
        const number = getComputedStyle(span, "::before").content;
        const range = document.createRange();
        range.selectNodeContents(span);
        return { number, top: Math.round(range.getClientRects()[0]?.top ?? -1) };
      }));
    let lines = await rows();
    expect(lines.map((l) => l.number)).toEqual(['counter(line)', 'counter(line)', 'counter(line)', 'counter(line)', 'counter(line)']);
    const tops = lines.map((l) => l.top);
    expect(tops[2] - tops[1]).toBeGreaterThan(tops[1] - tops[0]);
    // The text starts past the gutter in both layers, at the same x.
    const padding = await page.locator(".editor").evaluate((el) =>
      [...el.children].map((child) => getComputedStyle(child).paddingLeft));
    expect(padding[0]).toBe(padding[1]);
    expect(parseFloat(padding[0])).toBeGreaterThan(20);

    // Alt+Q on the long line fills it to 80 columns and leaves the title alone.
    await editor.evaluate((el) => { el.focus(); el.setSelectionRange(12, 12); });
    await page.keyboard.press("Alt+q");
    const value = await editor.inputValue();
    const filled = value.split("\n\n")[0].split("\n");
    expect(filled[0]).toBe("# Title");
    expect(filled.length).toBeGreaterThan(3);
    for (const line of filled) expect(line.length).toBeLessThanOrEqual(80);
    expect(filled.slice(1).join(" ")).toBe(LONG);
    await editor.press("Control+z");
    await expect(editor).toHaveValue(`# Title\n${LONG}\n\nlast line\n`);

    // General turns the numbers off and moves the fill column.
    await openSettings(page);
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("switch", { name: "Show line numbers" }).click();
    const columns = dialog.getByRole("spinbutton", { name: "Wrap paragraphs at this many columns" });
    await columns.fill("40");
    await columns.press("Tab");
    await page.keyboard.press("Escape");
    await expect(page.locator(".editor.numbered")).toHaveCount(0);
    await editor.evaluate((el) => { el.focus(); el.setSelectionRange(12, 12); });
    await page.keyboard.press("Alt+q");
    const narrow = (await editor.inputValue()).split("\n\n")[0].split("\n");
    for (const line of narrow) expect(line.length).toBeLessThanOrEqual(40);
    expect(await page.evaluate(() => [localStorage.getItem("agenttik.lineNumbers"), localStorage.getItem("agenttik.fillColumn")])).toEqual(["0", "40"]);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
