# PDF preview

Files ending in `.pdf` (case-insensitive) open in the built-in PDF viewer.
Preview fits the current page to the pane width and offers fixed zoom levels
and previous/next page controls. Switching away from Preview releases the
document. A new preview starts at page one. Unreadable PDFs show an error in
the pane. Working files also offer Hex and the usual Git Diff. A file opened
from a commit starts on Diff and its Preview shows the committed PDF, or the
parent's copy if the commit deleted it.

The viewer lazily loads the bundled PDF.js renderer and worker. It fetches
bytes from the project's raw file route, under the existing 16 MiB
preview limit, and renders one canvas at a time. Raw PDF responses use
`application/pdf`, attachment disposition, `no-store` and `nosniff`.
The viewer renders page graphics. It has no interactive PDF forms or text
selection.
