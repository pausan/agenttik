import { addLiveRow, takeFollowUp, upsertBackgroundMessage } from "./background-tasks.js";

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

export function endLive(messages) {
  const last = messages.at(-1);
  if (last?.streaming) last.streaming = false;
}

/* appendLive grows one message as deltas arrive instead of adding a bubble
   per token. */
function appendLive(messages, role, text) {
  const last = messages.at(-1);
  if (last?.streaming && last.role === role) {
    last.content += text;
    return;
  }
  endLive(messages);
  messages.push({ role, content: text, created_at: Date.now(), streaming: true });
}

/* drawLive draws one streamed event in a transcript. Drawing one the
   transcript already holds changes nothing: prose is placed by position and
   rows by id, so events can be drawn again over a session read. It returns
   false for a delta past a hole. */
export function drawLive(detail, msg) {
  const { messages } = detail;
  const ev = msg.event;
  const known = (id) => !!id && messages.some((m) => m.id === id);
  // The end of a reply the transcript is already past must not end the next.
  // No end means no prose before it; the turn's last done, with stats, has none.
  const past = !msg.stats && detail.prose?.turn_id === msg.turn_id && detail.prose.end > (msg.end || 0);
  switch (ev.type) {
    case "text": {
      // A server too old to place its deltas.
      if (!msg.end) {
        appendLive(messages, "assistant", ev.text || "");
        break;
      }
      const step = takeProse(detail.prose, msg.turn_id, msg.end, ev.text || "");
      if (!step) return false;
      detail.prose = step.at;
      if (step.text) appendLive(messages, "assistant", step.text);
      break;
    }
    case "thinking":
      appendLive(messages, "thinking", ev.text);
      break;
    case "tool_use":
      // A subagent's call does not end the main agent's reply.
      if (!ev.tool) endLive(messages);
      else if (!known(msg.row_id)) {
        addLiveRow(messages, { id: msg.row_id, role: "tool", content: `${ev.tool.name} ${ev.tool.input || ""}`,
          created_at: Date.now() }, ev.tool.subagent);
      }
      break;
    case "error":
      if (!known(msg.row_id)) addLiveRow(messages, { id: msg.row_id, role: "error", content: ev.text, created_at: Date.now() });
      break;
    case "background":
      if (msg.message) upsertBackgroundMessage(messages, msg.message);
      break;
    case "follow_up":
      if (msg.message) takeFollowUp(messages, msg.message, msg.replaces);
      break;
    case "approval":
      // A subagent asks while the main agent may still be writing.
      if (!ev.approval?.subagent && !past) endLive(messages);
      break;
    case "approval_resolved":
      // Stored as it comes, above any reply still being written.
      if (msg.message && !known(msg.message.id)) addLiveRow(messages, msg.message, true);
      break;
    case "done":
      if (!past) endLive(messages);
      // A reply that failed while the turn goes on leaves the follow-up it
      // interrupted unprocessed, in place (specs/083-background-tasks.md).
      if (msg.message) takeFollowUp(messages, msg.message);
      break;
  }
  return true;
}

/* coversRead says whether the window holds all the prose a read brought. */
export function coversRead(at, prose) {
  return (at && prose && at.turn_id === prose.turn_id ? at.end : 0) >= (prose?.end || 0);
}

/* replaceTranscript puts a read's messages in place, then draws what streamed
   while it was out again. Thinking is not: the store never holds it, so there
   is no telling where it went. A turn that is over is held whole, so whatever
   of it still arrives is skipped. */
export function replaceTranscript(detail, read, streamed) {
  detail.messages = read.messages;
  detail.prose = read.prose ||
    (read.running ? null : { turn_id: read.turns.at(-1)?.id || 0, end: Infinity });
  for (const msg of streamed) if (msg.event.type !== "thinking") drawLive(detail, msg);
}

/* missesProse says whether the last delta that streamed is still not drawn. */
export function missesProse(at, streamed) {
  const last = streamed.findLast((m) => m.event.type === "text" && m.end);
  return !!last && takeProse(at, last.turn_id, last.end, last.event.text || "")?.text !== "";
}
