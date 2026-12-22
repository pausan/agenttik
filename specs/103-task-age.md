# Task age

The sidebar shows which tasks were left alone. A task that last ran 48 hours
ago or more has a grey title (`text-muted`) and a grey label with its age at
the end of the row. There is one grey, whether the task is three days or three
months old; the label tells them apart. A recent task has neither.

| Age            | Label |
|----------------|-------|
| under 48 hours | none  |
| under 7 days   | `3d`  |
| under 60 days  | `2w`  |
| under a year   | `3mo` |
| a year or more | `1y`  |

Unread stays bold, the open task stays in the primary colour, and dots and
marks keep theirs. A running task or one with queued prompts is never old.

The age is counted from `last_active_at`, sent on the sidebar's `SessionRef`.
Only a change of run status moves it: renaming or marking a task does not.
A remote running a version that does not send it shows no ages.

The label sits where the rename and archive buttons are. Those two show when
the row is hovered or reached with the keyboard, and the label hides. Stop and
the scheduled job's number are always in view. A device without hover shows
the label and the buttons together.

Only the sidebar does this. On a project's page and in the archive, grey means
archived and each row already says when it was last active.

`SideBar` re-reads the clock every ten minutes, and only rows whose label
changed are drawn again.

`task-age.test.js` checks the limits, `store_test.go` the field, and the
browser test in `tasks.spec.js` the colours, the swap on hover, and that a
queued task has no age.
