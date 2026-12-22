const DELIMITERS = [",", ";", "\t", "|", ":"];
const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });
const NUMBER = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i;

// Quotes may contain separators and line breaks. Incomplete edits still show
// their current field; blank physical lines do not create empty table rows.
// Fields are sliced from the text rather than built a character at a time:
// one string per field instead of one per character keeps a 16 MiB table
// within a small multiple of its own size.
function records(text, delimiter, limit = Infinity) {
  const rows = [];
  // field holds what is already decoded; from..i is the run not yet copied.
  let row = [], field = "", from = 0, quoted = false, started = false;
  for (let i = 0; i < text.length; i++) {
    const char = text[i];
    if (quoted) {
      if (char === '"') {
        field += text.slice(from, i);
        if (text[i + 1] === '"') { field += '"'; i++; }
        else quoted = false;
        from = i + 1;
      }
    } else if (char === '"' && !started) {
      quoted = true;
      started = true;
      from = i + 1;
    } else if (char === delimiter) {
      row.push(field + text.slice(from, i));
      field = "";
      from = i + 1;
      started = false;
    } else if (char === "\n" || char === "\r") {
      if (started || row.length) {
        row.push(field + text.slice(from, i));
        rows.push(row);
      }
      if (char === "\r" && text[i + 1] === "\n") i++;
      row = [];
      field = "";
      from = i + 1;
      started = false;
      if (rows.length >= limit) return rows;
    } else started = true;
  }
  // A text cut short ends inside its last record; the caller may drop it.
  rows.unterminated = started || row.length > 0;
  if (rows.unterminated) {
    row.push(field + text.slice(from));
    rows.push(row);
  }
  return rows;
}

function detectDelimiter(text) {
  // Bound sniffing work even for a file consisting of one very long record.
  const sample = text.slice(0, 64 * 1024);
  let best = ",", score = 0, columns = 0;
  for (const delimiter of DELIMITERS) {
    const rows = records(sample, delimiter, 32);
    const widths = new Map();
    for (const row of rows) {
      if (row.length > 1) widths.set(row.length, (widths.get(row.length) || 0) + 1);
    }
    for (const [width, count] of widths) {
      const consistency = count / rows.length;
      if (consistency > score || (consistency === score && width > columns)) {
        best = delimiter;
        score = consistency;
        columns = width;
      }
    }
  }
  return best;
}

// partial marks text cut off at a size limit: its last record is dropped
// unless the text happens to end between records.
export function parseCSV(text, partial = false) {
  text = text.replace(/^\uFEFF/, "");
  const delimiter = detectDelimiter(text);
  const recordsList = records(text, delimiter);
  if (partial && recordsList.unterminated) recordsList.pop();
  const header = recordsList.shift() || [];
  let columns = header.length;
  const rows = recordsList.map((cells, index) => {
    columns = Math.max(columns, cells.length);
    return { cells, index };
  });
  return { delimiter, header, columns, rows, partial };
}

export function nextCSVSort(sort, column) {
  if (sort.column !== column) return { column, direction: "ascending" };
  if (sort.direction === "ascending") return { column, direction: "descending" };
  return { column: null, direction: "none" };
}

export function sortCSVRows(rows, { column, direction }) {
  if (column === null || direction === "none") return rows;
  const values = new Map();
  let numeric = true;
  for (const row of rows) {
    const value = (row.cells[column] || "").trim();
    values.set(row, value);
    if (value && (!NUMBER.test(value) || !Number.isFinite(Number(value)))) numeric = false;
  }
  const sign = direction === "ascending" ? 1 : -1;
  return rows.slice().sort((a, b) => {
    const left = values.get(a), right = values.get(b);
    const comparison = !left || !right ? (left ? 1 : right ? -1 : 0)
      : numeric ? Number(left) - Number(right) : collator.compare(left, right);
    return sign * comparison || a.index - b.index;
  });
}
