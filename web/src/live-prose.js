/* Streamed prose is placed by position. Every text delta says where it ends in
   its turn's prose, in UTF-16 units, and the window keeps how far it holds
   that prose as `{ turn_id, end }`. A session read hands back the same pair.
   See specs/004-ui.md, Live updates.

   takeProse returns the part of a delta to draw and the position after it:
   "" when the transcript holds it all already, and null when prose before it
   never arrived — the window then reads the session again. */
export function takeProse(at, turn, end, text) {
  if (at && turn < at.turn_id) return { at, text: "" };
  const have = at && turn === at.turn_id ? at.end : 0;
  const start = end - text.length;
  if (start > have) return null;
  if (end <= have) return { at, text: "" };
  return { at: { turn_id: turn, end }, text: text.slice(have - start) };
}

/* heldProseEnd folds deltas held while a read was out into the window's
   position, then says how much of `turn`'s prose the window has: 0 if it
   never reached that turn. syncMessages compares this with a read's prose to
   decide whether the held deltas already cover what the read brought back. */
export function heldProseEnd(at, held, turn) {
  for (const m of held || []) {
    const step = takeProse(at, m.turn_id, m.end, m.event.text || "");
    if (!step) break;
    at = step.at;
  }
  return at && turn === at.turn_id ? at.end : 0;
}
