# CSV previews

`.csv` and `.tsv` files offer Preview beside Edit and Diff. The table reads
the tab's current text, including unsaved edits. The first nonblank record is
the header. All columns render, including columns present only in later rows;
missing cells are empty and unnamed headers use `Column N`. Wide tables scroll
horizontally in the file pane. Headers stay visible during vertical scrolling.
Values render as text, including markup, spaces and embedded line breaks.

Separator detection tries commas, semicolons, tabs, pipes and colons. It samples
at most 64 KiB and 32 records per candidate, preferring the most consistent
multi-column width, then the larger width. Remaining ties prefer candidates
in that order. Comma is the fallback for single-column files. Parsing supports
double-quoted fields, doubled quote escapes, quoted line breaks, LF, CRLF and
CR endings, a leading UTF-8 BOM and trailing empty fields. Blank physical
lines are skipped. Unclosed quoted fields remain visible during editing.

Clicking a header cycles ascending, descending and original file order.
Choosing another column starts ascending. A column whose nonempty cells are
finite decimal numbers (including signs and exponents) sorts numerically;
other columns use locale-aware, case-insensitive natural text order. Empty
cells sort first ascending and last descending. Ties retain file order in
both directions. Sorting changes only the preview. Changed text resets sorting
and pagination.

Pages contain at most 200 data rows or 10,000 cells, with at least one row.
Previous/Next controls appear for larger tables; all rows remain accessible.
Sorting applies to the full loaded file and returns to the first page.

## Files over 2 MiB

The file endpoint sends at most 2 MiB as JSON, and such a tab is read-only.
For these tabs the table instead fetches `GET /api/projects/:id/raw`, which
serves `.csv` as `text/csv` and `.tsv` as `text/tab-separated-values`, both
UTF-8 and `nosniff`. The raw endpoint sends up to 16 MiB. A larger table
sends its first 16 MiB with `X-Partial: true`, where images and PDFs over the
cap are refused. The parser then drops the last record if the cut fell inside
it, and the table says "Showing the first N rows. The rest of the file is too
large to preview." Turn output tables ([090](090-turn-outputs.md)) always
load this way, since they are never edited.

The component keeps the parsed rows in a `shallowRef` and drops the text.
The parser slices each field out of the text instead of building it one
character at a time. On a 16 MiB, 182,361-row file in Node, parsing takes
about 140 ms and retains 91 MB; character-by-character it took 300 ms and
retained 240 MB.

Unit tests cover detection, quoted and incomplete fields, record widths,
numeric/text sorting, stable ties, the three-click cycle and dropping a cut
record. Browser tests cover actual header clicks, plain-text rendering,
unsaved edits, empty files, all columns, paging, sorting across pages, a
3 MiB file read whole and an 18.6 MB file shown up to its cap. Go tests cover
the raw table route, its revisions and its partial header.
