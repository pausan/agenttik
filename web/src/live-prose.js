/* Streamed prose is placed by position. Every text delta says where it ends in
   its turn's prose, in UTF-16 units, and the window keeps how far it holds
   that prose as `{ turn_id, end }`. A session read hands back the same pair.
   See specs/014-transcript-messages.md.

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
