import { execFileSync } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { addProject, expect, inspector, openProject, sidebar, test } from "../fixtures.js";

function twoPagePDF() {
  const stream = (paint) => `<< /Length ${paint.length} >>\nstream\n${paint}\nendstream`;
  const objects = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    "<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Contents 5 0 R >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Contents 6 0 R >>",
    stream("1 0 0 rg 0 0 100 100 re f"),
    stream("0 0 1 rg 0 0 100 100 re f"),
  ];
  let pdf = "%PDF-1.4\n";
  const offsets = objects.map((object, i) => {
    const offset = pdf.length;
    pdf += `${i + 1} 0 obj\n${object}\nendobj\n`;
    return offset;
  });
  return pdf + `xref\n0 7\n0000000000 65535 f \n`
    + offsets.map((offset) => `${String(offset).padStart(10, "0")} 00000 n \n`).join("")
    + `trailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n${pdf.length}\n%%EOF\n`;
}

test("PDFs open in Preview, render pages, and offer Hex", async ({ page }) => {
  const dir = await mkdtemp(join(tmpdir(), "agenttik-pdf-"));
  try {
    await writeFile(join(dir, "report.PDF"), twoPagePDF());
    await writeFile(join(dir, "broken.pdf"), "Invalid PDF");
    await addProject(page, dir);
    await openProject(page, dir);
    const tree = sidebar(page);
    await tree.getByRole("tab", { name: "Tree" }).click();
    await tree.getByRole("button", { name: "report.PDF", exact: true }).click();
    await expect(page.getByRole("tab", { name: "Preview", exact: true })).toHaveAttribute("aria-selected", "true");
    await expect(page.getByRole("tab", { name: "Edit", exact: true })).toHaveCount(0);

    const viewer = page.getByRole("region", { name: "PDF viewer" });
    const pixel = (canvas) => canvas.evaluate((el) => Array.from(el.getContext("2d").getImageData(10, 10, 1, 1).data));
    const first = viewer.getByRole("img", { name: "PDF page 1", exact: true });
    await expect(first).toBeVisible();
    expect(await pixel(first)).toEqual([255, 0, 0, 255]);
    await expect(viewer.getByRole("button", { name: "Previous PDF page" })).toBeDisabled();
    await viewer.getByRole("button", { name: "Next PDF page" }).click();
    const second = viewer.getByRole("img", { name: "PDF page 2", exact: true });
    await expect(second).toBeVisible();
    expect(await pixel(second)).toEqual([0, 0, 255, 255]);
    await expect(viewer.getByRole("button", { name: "Next PDF page" })).toBeDisabled();
    await viewer.getByLabel("PDF zoom").selectOption("200");
    await expect(second).toHaveCSS("width", "200px");

    await page.getByRole("tab", { name: "Hex", exact: true }).click();
    await expect(page.getByRole("button", { name: "Byte 00000000: 25", exact: true })).toBeVisible();
    await page.getByRole("tab", { name: "Preview", exact: true }).click();
    await expect(first).toBeVisible();

    await tree.getByRole("button", { name: "broken.pdf", exact: true }).click();
    await expect(viewer.getByRole("alert")).toContainText("Cannot open PDF");
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("a deleted PDF can be previewed from the commit that removed it", async ({ page }) => {
  const dir = await mkdtemp(join(tmpdir(), "agenttik-pdf-history-"));
  const git = (...args) => execFileSync("git", args, { cwd: dir });
  try {
    git("init", "-q");
    git("config", "user.name", "Test");
    git("config", "user.email", "test@example.com");
    await writeFile(join(dir, "report.pdf"), twoPagePDF());
    git("add", "report.pdf");
    git("commit", "-qm", "Add report");
    git("rm", "-q", "report.pdf");
    git("commit", "-qm", "Remove report");

    await addProject(page, dir);
    await openProject(page, dir);
    const pane = inspector(page);
    await pane.getByRole("tab", { name: "Commits", exact: true }).click();
    await pane.getByRole("button", { name: /Remove report/ }).click();
    await pane.locator('button[data-path="report.pdf"]').click();
    await expect(page.getByRole("tab", { name: "Diff", exact: true })).toHaveAttribute("aria-selected", "true");
    await page.getByRole("tab", { name: "Preview", exact: true }).click();
    await expect(page.getByRole("img", { name: "PDF page 1", exact: true })).toBeVisible();
    await expect(page.getByRole("tab", { name: "Hex", exact: true })).toHaveCount(0);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
