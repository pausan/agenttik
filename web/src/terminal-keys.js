/* The extra-keys row a terminal shows on a touch screen — see
   specs/073-terminals.md#touch-keys. A phone's keyboard has no Esc, Ctrl, Tab
   or arrows, so the row supplies them. This is only the key → bytes part; the
   view draws the buttons and sends what this returns. */

export const KEYS = [
  { id: "esc", label: "Esc" },
  { id: "tab", label: "Tab" },
  { id: "ctrl", label: "Ctrl", modifier: true },
  { id: "alt", label: "Alt", modifier: true },
  { id: "left", label: "←", name: "Left" },
  { id: "up", label: "↑", name: "Up" },
  { id: "down", label: "↓", name: "Down" },
  { id: "right", label: "→", name: "Right" },
  { id: "|", label: "|" },
  { id: "~", label: "~" },
  { id: "/", label: "/" },
  { id: "-", label: "-" },
];

const ARROWS = { up: "A", down: "B", right: "C", left: "D" };

/* A modifier is off, armed for the next key ("once") or held until tapped
   again ("locked"). Tapping steps it along that cycle. */
export function nextModifier(state) {
  return state === "off" ? "once" : state === "once" ? "locked" : "off";
}

/* ctrlChar is what Ctrl does to one typed character, as a terminal sends it:
   letters and @[\]^_ become C0 controls, space is NUL and ? is DEL. Anything
   else has no control form and is sent as typed. */
function ctrlChar(ch) {
  const code = ch.charCodeAt(0);
  if (ch === " ") return "\x00";
  if (ch === "?") return "\x7f";
  if ((code >= 0x40 && code <= 0x5f) || (code >= 0x61 && code <= 0x7a)) {
    return String.fromCharCode(code & 0x1f);
  }
  return ch;
}

/* modify applies held modifiers to text from the keyboard. Only the first
   character takes them, as it would on a hardware keyboard. Input that starts
   with ESC is already a sequence — an arrow, or the emulator answering a
   query — and passes untouched. */
export function modify(data, { ctrl, alt }) {
  if (!data || data[0] === "\x1b" || (!ctrl && !alt)) return data;
  const first = ctrl ? ctrlChar(data[0]) : data[0];
  return (alt ? "\x1b" : "") + first + data.slice(1);
}

/* keyBytes is what a row key sends. Arrows follow the program's cursor-key
   mode — vim and less switch to the SS3 form and ignore the CSI one — and
   take xterm's modifier parameter, so Ctrl+← moves a word in a shell. */
export function keyBytes(id, { ctrl = false, alt = false, appCursor = false } = {}) {
  const arrow = ARROWS[id];
  if (arrow) {
    const mod = 1 + (alt ? 2 : 0) + (ctrl ? 4 : 0);
    if (mod > 1) return `\x1b[1;${mod}${arrow}`;
    return (appCursor ? "\x1bO" : "\x1b[") + arrow;
  }
  if (id === "esc") return alt ? "\x1b\x1b" : "\x1b";
  if (id === "tab") return alt ? "\x1b\t" : "\t";
  return modify(id, { ctrl, alt });
}
