// Count without allocating one string per line on each keystroke.
export function lineCount(text) {
  let count = 1;
  for (let at = text.indexOf("\n"); at >= 0; at = text.indexOf("\n", at + 1)) count++;
  return count;
}

export function largeFile(text, lines = lineCount(text)) {
  return text.length > 400_000 || lines >= 10_000;
}

// Large editors do not wrap, so a selected line needs no DOM mirror.
export function revealText(area, start, end = start) {
  area.setSelectionRange(start, end);
  const style = getComputedStyle(area);
  const line = lineCount(area.value.slice(0, start)) - 1;
  area.scrollTop = Math.max(0, line * parseFloat(style.lineHeight) - area.clientHeight / 3);
  const canvas = area.ownerDocument.createElement("canvas");
  const context = canvas.getContext("2d");
  context.font = style.font;
  const from = area.value.lastIndexOf("\n", start - 1) + 1;
  const column = area.value.slice(from, start).replace(/\t/g, "  ");
  area.scrollLeft = Math.max(0, context.measureText(column).width - area.clientWidth / 3);
}

/* Alt+Q: rewrap a paragraph to `width` columns, like Emacs' fill-paragraph.

   A line's lead is its indentation plus any quote or line-comment markers
   (`>`, `//`, `#`, `;`, `--`), so a comment or a quote refills inside its
   markers. Lines belong to one paragraph while they are not blank and their
   leads carry the same markers; a list item (`-`, `*`, `+`, `1.`) always
   starts a new one, so a list is not folded into a single item, and its
   continuation lines hang under the item's text.

   With no selection the paragraph under the caret is filled and the caret
   stays on the same character; with one, every paragraph it touches is, and
   the result is selected. Returns null when there is nothing to change. */
const LEAD = /^[ \t]*(?:(?:>|\/\/+|#+|;+|--)(?=[ \t]|$)[ \t]*)*/;
const ITEM = /^(?:[-*+]|\d+[.)])[ \t]+(?=\S)/;

function parse(line) {
  const lead = LEAD.exec(line)[0];
  const rest = line.slice(lead.length);
  return {
    lead,
    key: lead.replace(/\s+/g, ""),
    item: ITEM.exec(rest)?.[0] ?? "",
    blank: !rest.trim(),
  };
}

// The paragraph's lines, first to last, that contain line `at`.
function paragraph(parsed, at) {
  if (parsed[at].blank) return null;
  let first = at;
  while (first > 0 && !parsed[first].item && joins(parsed[first - 1], parsed[first])) first--;
  let last = at;
  while (last + 1 < parsed.length && !parsed[last + 1].item && joins(parsed[last], parsed[last + 1])) last++;
  return [first, last];
}

function joins(above, below) {
  return !above.blank && !below.blank && above.key === below.key;
}

function fill(lines, parsed, first, last, width) {
  const head = parsed[first];
  const opening = head.lead + head.item;
  const hanging = head.item
    ? head.lead + " ".repeat(head.item.length)
    : (first < last ? parsed[first + 1].lead : head.lead);
  const words = [];
  for (let i = first; i <= last; i++) {
    const skip = parsed[i].lead.length + (i === first ? head.item.length : 0);
    words.push(...lines[i].slice(skip).split(/\s+/).filter(Boolean));
  }
  const out = [];
  let line = opening;
  let empty = true;
  for (const word of words) {
    if (!empty && line.length + 1 + word.length > width) {
      out.push(line);
      line = hanging + word;
    } else {
      line += (empty ? "" : " ") + word;
    }
    empty = false;
  }
  out.push(line);
  return { out, prefixes: out.map((_, i) => (i ? hanging : opening).length) };
}

// Non-space characters of the paragraph's words before `col` on line `row`.
function wordChars(lines, parsed, first, row, col) {
  let n = 0;
  for (let i = first; i <= row; i++) {
    const skip = parsed[i].lead.length + (i === first ? parsed[first].item.length : 0);
    const end = i === row ? col : lines[i].length;
    if (end > skip) n += lines[i].slice(skip, end).replace(/\s+/g, "").length;
  }
  return n;
}

function offsetOfWordChars(out, prefixes, n) {
  let at = 0;
  for (let i = 0; i < out.length; i++) {
    const line = out[i];
    for (let c = prefixes[i]; c < line.length; c++) {
      if (/\s/.test(line[c])) continue;
      if (n === 0) return at + c;
      n--;
    }
    if (n === 0 && i === out.length - 1) return at + line.length;
    at += line.length + 1;
  }
  return at - 1;
}

export function fillParagraph(text, start, end, width) {
  const lines = text.split("\n");
  const parsed = lines.map(parse);
  const rowOf = (at) => lineCount(text.slice(0, at)) - 1;
  const fromRow = rowOf(start);
  const toRow = start === end ? fromRow : rowOf(Math.max(start, end - 1));
  const blocks = [];
  for (let row = fromRow; row <= toRow; row++) {
    const range = paragraph(parsed, row);
    if (!range) continue;
    blocks.push(range);
    row = range[1];
  }
  if (!blocks.length) return null;

  const offsetOfRow = (row) => {
    let at = 0;
    for (let i = 0; i < row; i++) at += lines[i].length + 1;
    return at;
  };
  const firstRow = blocks[0][0];
  const lastRow = blocks[blocks.length - 1][1];
  const regionStart = offsetOfRow(firstRow);
  const regionEnd = offsetOfRow(lastRow) + lines[lastRow].length;

  const pieces = [];
  let row = firstRow;
  let caret = -1;
  for (const [first, last] of blocks) {
    while (row < first) pieces.push(lines[row++]);
    const { out, prefixes } = fill(lines, parsed, first, last, width);
    if (start === end) {
      const before = pieces.reduce((sum, piece) => sum + piece.length + 1, 0);
      const n = wordChars(lines, parsed, first, fromRow, start - offsetOfRow(fromRow));
      caret = regionStart + before + offsetOfWordChars(out, prefixes, n);
    }
    pieces.push(...out);
    row = last + 1;
  }
  const region = pieces.join("\n");
  const next = text.slice(0, regionStart) + region + text.slice(regionEnd);
  if (next === text) return null;
  if (start === end) return { text: next, start: caret, end: caret };
  return { text: next, start: regionStart, end: regionStart + region.length };
}
