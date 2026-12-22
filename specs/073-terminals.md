# Terminals

A terminal is an interactive shell running in a project's folder, drawn in a
tab of its own beside the conversation. It is the same folder the agent works
in, so a `git diff` or a `make test` next to the transcript needs no second
window and no second way of finding the checkout.

## What is on screen

Two things open one: the button at the right-hand end of the line of chord
hints under the prompt box, **Terminal**, and `Ctrl+Alt+T` — `Cmd+Alt+T` on
macOS, and rebindable in Settings like the rest
([015](015-settings-shortcuts.md)). Each press opens another shell in the
current project's folder, as a tab in that project's strip named after the
shell and numbered — `fish 1`, `fish 2`. The tab's `×` closes the terminal,
which ends the shell and everything it started. A shell that ends itself —
`exit`, or Ctrl+D — takes its tab with it.

The button is not drawn on a phone, and is not drawn over a terminal or a file,
which have no prompt bar. It needs a task open, since that is what puts the
prompt bar on screen. The chord asks for less — a selected project and nothing
else — so it is what opens a second terminal from the first, and what opens
one over a file or over a project with no task yet. Held down it opens one
terminal rather than one per repeat, since each is a process.

Terminals belong to the project, not to a conversation:

- Selecting another project hides them with the rest of that project's strip,
  and leaves every shell running.
- Coming back shows them again, in the order they were opened.
- Changing which task is in front changes nothing about them. A project has one
  context slot ([008](008-project-workspaces.md)) and a terminal is an
  independent tab beside it, like a file.

They are not saved with the rest of the strip. A shell does not outlive the app
that started it, so quitting ends every terminal and a fresh launch has none —
which is what closing a terminal window does anywhere else. A *reloaded* window
is different: the server is still up and its shells with it, so the tabs come
back. That falls out of where the list is kept rather than being a special case:
the UI asks the server which terminals a project has whenever that project is
selected, and reconciles its tabs with the answer.

Deleting a project ends its terminals, beside stopping its tasks.

## Expanding

**Expand terminal**, at the right of the tab strip on desktop, hides both
sidebars and their splitters so the shell gets the whole window; the strip
stays and holds **Restore terminal**. Escape does not restore: it belongs to
the shell, and vim or less need it. Either button hands the keyboard back to
the shell. As with an expanded conversation ([004](004-ui.md)), switching tabs
or projects exits it and it is not saved between launches.

## Clipboard

Right-click the terminal for **Copy** and **Paste**. Copy uses the terminal's
selected text and is disabled without a selection. Paste reads clipboard text
and passes it through xterm.js, preserving newline handling and bracketed paste
for programs that enable it. Closing the menu returns focus to the terminal.
Clipboard access failures use the app's error notification.

`Ctrl+Shift+C` copies and `Ctrl+Shift+V` pastes. Native keyboard copy/paste
continues to work; `Ctrl+C` still goes to the shell to interrupt a command.

## Touch keys

A phone keyboard has no Esc, Ctrl, Tab or arrows, so on a touch screen
(`pointer: coarse`) the terminal has a row of keys under it: `Esc` `Tab`
`Ctrl` `Alt` `←` `↑` `↓` `→` `|` `~` `/` `-`. The app's height follows the
visual viewport ([055](055-mobile-layout.md)), so the row sits just above the
on-screen keyboard. Without a touch screen it is not drawn. Each key is at least
as wide as its label, and the symbols are narrower than the rest so that the
whole row fits a 360px phone; a narrower one scrolls it sideways.

- **Ctrl and Alt are sticky.** A tap arms one for the next key, from the row or
  from the phone's keyboard, then it lets go. A second tap locks it until a
  third. Ctrl turns a typed letter or `@[\]^_` into its control code, space
  into NUL and `?` into DEL; Alt prefixes ESC. Only the first character of a
  typed chunk takes them. Input that starts with ESC — an arrow, or the
  emulator answering a query — neither takes nor uses up a held modifier.
- **Arrows follow the cursor-key mode.** They send `ESC O A` when the program
  has switched to application cursor keys (vim, less) and `ESC [ A`
  otherwise. With Ctrl or Alt held they send xterm's modified form,
  `ESC [ 1 ; 5 D` for Ctrl+←.
- **The keys never take focus.** They cancel `pointerdown` and `mousedown`, so
  the terminal keeps the keyboard and the phone's keyboard stays open.
- Their bytes go through `term.input`, like typing, so the view scrolls to the
  prompt. The key → bytes mapping is in `web/src/terminal-keys.js`.

## The shell

`$SHELL`, or the first of `/bin/bash` and `/bin/sh` that exists; on Windows the
first of `pwsh.exe`, `powershell.exe` and `cmd.exe` on `PATH`. A terminal that
is not the shell you configured is a terminal with the wrong aliases, prompt and
history.

No login flag. Started on a tty with no command to run, every common shell is
already interactive and reads its interactive startup file; asking for a login
shell as well would re-read the profile on every tab.

The environment is the app's own, with `TERM=xterm-256color` and
`COLORTERM=truecolor` replacing whatever it inherited. Without `TERM` anything
using curses refuses to start.

## How it travels

Output comes back over SSE and keystrokes go out over POST. A WebSocket is the
obvious shape for a terminal and is not available: the desktop window is served
through a Wails `http.Handler`, which can stream a response but cannot be
hijacked into a two-way connection. SSE is the one live channel that works in
the window, in a browser and through the exposed server
([043](043-exposed-server.md)) alike.

| Route | What it does |
|-------|--------------|
| `GET /api/projects/:id/terminals` | the project's shells, oldest first |
| `POST /api/projects/:id/terminals` | start one, optionally at a given size |
| `DELETE /api/terminals/:id` | end one |
| `POST /api/terminals/:id/input` | keystrokes, as raw bytes |
| `POST /api/terminals/:id/resize` | a changed pane size |
| `GET /api/stream/terminals?ids=…` | every open terminal's output |

One stream carries every terminal, each frame naming its own, for the same
reason `/api/stream` carries every session ([004](004-ui.md#live-updates)): a
browser holds only a handful of connections to one origin. It is a *second*
stream rather than part of that one because the two carry different things — a
`find /` in a terminal writes faster than anything a turn publishes, and a
watcher that falls behind is dropped. Sharing one connection would let a busy
shell cost the window its session events.

Both streams are gzipped when the client accepts it, with the compressor
flushed at the end of every batch, so nothing waits for more output. A shell
writing fast is read a few dozen bytes at a time, and each frame carries its
terminal's id, its count and the JSON around them. So each send takes every
frame already queued and joins each run of one terminal's output into one
frame of up to 64 KiB (`terminals.Coalesce`). Nothing is held back to be
joined. The session stream likewise writes every event already queued, up to
256, under one flush. On a slow link to a remote machine this is most of the
difference: `seq 1 20000` went from 2,968 frames and 395 KB to a few hundred
frames, about 60 KB gzipped.

### Resuming

Each terminal keeps the last 256KB of its output, and each watcher says how many
bytes of it that view already has: `?ids=<id>:<from>`. Every frame carries the
count it brings the watcher to, which the next request sends back.

This is what makes the shared stream safe. The stream is reopened whenever the
set of terminals on it changes, so without a resume point, opening a second
terminal would redraw the first one's screen on top of the screen already
showing it. A watcher with nothing, or one so far behind that what it missed has
been trimmed away, is handed the scrollback as a whole screen instead, flagged
`reset` so the view clears before writing it. A watcher that falls too far
behind has its stream closed, which is not a loss: reconnecting resumes it.

A redrawn history is also flagged `replay`, even when it is untrimmed and needs
no reset. The emulator draws it with terminal-query replies suppressed: old
cursor, capability, color and mode queries must not inject answers into the
shell prompt when a tab is selected again or the window reloads. The first
watcher answers pending shell startup queries. Live output and incremental
reconnects keep their replies enabled for running programs.

The view writes arriving output immediately when idle. Frames received during
a write join the next batch, up to 128 KiB of combined bytes. A reset or a
change in replay state starts a new batch. Single frames, including a history
snapshot, keep their original size. This avoids paying an emulator timer for
every small pty read while keeping joined parser work small enough for input
and paint between writes. Disposing a view releases queued frames.

The view finishes parsing each batch before changing its replay state or
resetting for the next batch. Query handlers fall through to xterm.js so screen
and color changes still apply, including commands that mix color setters and
queries. Only synchronous query replies are muted; keyboard, paste and mouse
input keep working between parser slices.

Clearing scrollback (`CSI 3 J`, used by `clear`) resumes following new output.
A parser handler lets xterm perform the erase, then scrolls to the bottom in
a microtask. This keeps rapid output from remaining pinned to the top of the
new scrollback. Other erase modes and ordinary scrollback reading keep their
normal behavior.

The replay is a byte slice cut at an arbitrary point, so a very old escape
sequence can be halved by the cut. An emulator discards a partial sequence,
which is why the cut is allowed to be that careless.

### Keystrokes

One request per terminal is in flight at a time. Two would be free to arrive in
either order, and a shell given its input out of order is a shell given
different input. Anything typed while one is in flight joins the next, so
holding a key down costs one request rather than thirty.

The joined keystrokes go out as one flat byte array, never as a `Blob`. Linux
WebKit segfaults inside Wails' URI-scheme handler when it reads a `Blob` body,
which took the whole app down on the first character typed — the same crash
pasted images avoid ([056](056-pasted-images.md)).

A resize is sent as soon as the pane has been measured — until the shell is
told, it is drawing its prompt for a window it is not in — and every resize
after that waits for the dragging to stop, since a full-screen program redraws
itself on each one.

## Choices

**A pseudo-terminal, not a pipe.** `app/internal/terminals` runs the shell on a
pty through `github.com/aymanbagabas/go-pty`, which is ConPTY on Windows and
`openpty` everywhere else. A shell on a pipe is not interactive, draws no
prompt, and refuses to run anything that wants a tty — which is most of what a
terminal is for.

**The parent lets go of the slave end.** Once the shell has started, this
process closes its copy of the pty's slave end. Holding it keeps the master
readable forever, so a shell that exited on its own would never reach the end of
its output and its tab would sit on a dead screen waiting for more.

**Nothing reaches SQLite.** A shell is a running thing, and a row saying one
used to exist would only ever describe a process that had already gone. The
manager holds them for as long as the process does, and `Shutdown` ends them.

**Closing a terminal ends its process group.** Closing the pty hangs the shell
up, and a `SIGKILL` two seconds later takes anything that ignored the hangup. A
build left running in a closed terminal ends with it rather than carrying on
unattached — the same rule `app/internal/process` applies to a stopped turn.

**A closed terminal is not on the reopen stack.** `Ctrl+Shift+T`
([007](007-task-closing.md)) brings back a view of something still there.
Closing a terminal ends the shell, so there is nothing to bring back.

**The emulator is loaded when one is first opened.** xterm.js is a couple of
hundred kilobytes, in a chunk of its own, so a launch that never opens a
terminal never pays for it — see [052](052-launch-budget.md).

**The button sits with the chord hints.** That line is already the quiet one
under the prompt, and the right-hand end of it is empty. A terminal is not a
prompt action, so putting it in the Send menu ([012](012-task-queue.md)) would
say that it was.

**The new-terminal and clipboard chords are handled by the UI.** xterm.js
turns `Ctrl+Alt+T` into an escape sequence and then stops the event, so the
window's handler would never see it from inside a terminal — which is where it
is wanted most, the button not being drawn there. A custom key event handler
runs before any of that and hands the new-terminal chord back to the page. Clipboard chords copy or paste
in the view. Everything
else typed at a terminal is the shell's: `Ctrl+W` there erases a word rather
than closing the tab.

## Validation

`app/internal/terminals` is tested against real shells: a command runs in the
project's folder, a late watcher is handed the screen, one stream carries
several terminals, a resize reaches the shell, a shell that exits reaches its
watcher, and the scrollback stays capped. `Coalesce` is tested for which
frames it joins and where it stops. `api_terminals_test.go` covers the
routes and the 404 a terminal that has gone answers with.

`web/src/shortcuts.test.js` holds the chord apart from the three other things
`T` is bound to — the Tree panel, a new task, a reopened tab — which only
exact-modifier matching separates.

`web/src/terminals.test.js` covers the two careful parts of the client:
keystrokes keep their order across an in-flight request, report-mode bytes are
not widened into text, keystrokes travel as bytes rather than as a `Blob`, and
a reopened stream resumes each terminal where its view got to.
`web/src/terminal-output.test.js` checks silent replay, input during replay,
live replies after queued historical output, byte order across UTF-8 and escape
boundaries, bounded batches, reset/replay boundaries, following after a
scrollback clear, and disposal during a pending write. The Go tests distinguish
first-watch startup output, redrawn history,
incremental reconnects and live frames.

`make test-desktop-terminal` types through the real module inside Wails/WebKit,
where a `Blob` body is a native crash rather than a failed assertion
([005](005-testing.md)).

`e2e/tests/terminals.spec.js` drives the whole thing in a browser — a command
running in the project's folder, closing a terminal, switching project and back
to find the same two in the same order still holding what was typed, a second
task leaving them alone, `exit` taking a tab with it, and the chord opening one
from the prompt box and then a second from inside the terminal it just opened.
It also checks clipboard menu actions, disabled Copy without a selection,
focus after menu dismissal, and the copy/paste keyboard shortcuts.
Local and remote-client regressions replay cursor, capability, color and mode
queries across tab switches and reloads, then click and focus the terminal and
verify that only the typed command reaches the shell. Live queries still get
their replies.
The fixture pins `SHELL` to `/bin/sh` so the tab names and the screen read the
same on every machine.

`e2e/tests/terminal-speed.spec.js` checks final rendered output for listings of
20,000, 200,000 and 1,000,000 lines, including repeated clears, and Ctrl+C
followed by another command during continuous output. The budgets are five
seconds for the smaller listings and interrupt, and fifteen seconds for the
million-line listing. See [079](079-ui-performance.md) for measurements.
