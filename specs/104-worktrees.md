# Worktrees

A git repository can be checked out in several folders, each on its own
branch. A project shows the worktrees of its repository in two places: the
branch list, to look inside one, and the sidebar, for those with work in them.
A repository with one folder looks as if none of this existed, except for
**New worktree…** at the end of the branch list.

## A worktree is a project under a project

A worktree in use is a `projects` row whose `parent_project_id` is the project
it belongs to. Its tasks, jobs, queue, Tree, terminals, file tabs and watcher
are then those of any project, and tasks in two worktrees run at the same time.

- `GET /api/projects` nests it in its parent's `worktrees`. The parent also
  carries `worktree_count`, how many other folders git lists.
- Name, folder, order, prompt, mode, hiding, archiving and moving to another
  profile belong to the parent. Its own row keeps the run mode and the queue's
  pause. Removing the parent removes them all.
- The row is made the first time the worktree is looked at or worked in. It
  goes when the worktree is removed from agenttik, and its archived tasks move
  to the parent. If the folder was deleted some other way, its open tasks stay
  under a struck-through row and can be moved to another folder.
- A worktree folder that was added as a project of its own stays one. The list
  marks it `external`: it can be looked at, and **Work here** switches to it,
  but tasks do not move there.

`app/internal/worktrees` reads git's own files, without running git, for what
is needed on every project list: the branch and the other folders. Locked
worktrees, which tools make for a moment, are left out.

## The branch list

With more than one folder, the list in Commits ([013](013-project-logs.md))
starts with **Has a worktree**: branch and folder name, the project's own
first. The rest follow under **Branches**. A branch is in one group only, since
git refuses to check it out twice. This is only for the project's own
repository, not for one nested in it.

Picking a worktree is **looking**: the right panel shows its changes and
commits, files open from it, and nothing else moves. A blue note says which
folder is on screen and where the open task works, with:

- **Work here**, which opens the worktree's latest task, or a new one.
- **Remove…**, when it has no open tasks or jobs. Its folder is deleted and its
  branch stays. Uncommitted files are counted first and need a second yes. The
  project's own folder is never offered.
- **Back**.

Looking ends when another task or project comes to the front. The Tree stays on
the folder being worked in, so **Show in tree** is hidden meanwhile.

## The sidebar

While no worktree is in use, tasks sit right under the project. Once one is,
each folder in use has a row with its tasks under it, the project's own first.
A worktree is in use while it has open tasks or jobs, or is the one selected.
Its row leaves with its last task; the folder stays on disk.

A row shows the branch, the number of changed files, and commits ahead and
behind the project's own folder. The last two are read for the project in front
only. Its arrow folds its tasks. The other folders are one line, **N more
worktrees**, which opens the branch list. **Add worktree** is on the project's
row when it has more than one folder.

A click on the project goes back to the folder it was left in. The right panel
names the folder under **Workspace** when it is not the project's own.

## New worktree

The dialog asks for a branch, where to start it, and a folder, proposed beside
the project as `<project>-<branch>`. The setup command, such as `npm install`,
is kept for the project (`worktree_setup`) and typed into a terminal in the new
folder, so its output and any question it asks are in view. A task opens there,
or the task the dialog was opened for moves in.

## Moving a task

A task moves from its right-click menu, **Move to**, or by dragging it onto a
worktree's row. Nothing moves without the user asking.

- Only an idle task moves, and only within its project. Its threads and queued
  prompts go along.
- Files are not touched. Uncommitted ones stay in the folder it left.
- The transcript gets a line, *Moved to … The conversation continues.* It is a
  `messages` row with the role `moved`.
- `sessions.moved_from` holds the folder until the next turn, whose prompt then
  tells the agent where it now works.

The conversation continues in the CLI too, where that is possible. A provider
that can says so with `agent.Mover`:

| Provider | How |
|---|---|
| Claude Code | `--resume` finds a conversation from any worktree of the repository |
| Codex | every turn names its folder |
| OpenCode | exported, its paths rewritten, and imported under a new ID |
| API providers | the saved history is moved to the new folder |
| Others | a new conversation starts with the transcript in its first prompt |

## The offer

When a turn makes a worktree, a line above the prompt says **This task created
\<branch\>** with **Move task there** and **Not now**. It needs exactly one new
folder during the turn, named somewhere in the turn, since another task or a
terminal can make one at the same time. `sessions.worktree_offer` keeps it until
it is answered.

## API

| Call | |
|---|---|
| `GET /api/projects/:id/worktrees` | every folder, with `project_id` once opened |
| `POST /api/projects/:id/worktrees` | open `{path}`, or make `{branch, from, folder, setup}` |
| `DELETE /api/projects/:id/worktrees` | remove `{path}`; answers `confirmForce` and `changed` until sent `force` |
| `POST /api/projects/:id/move-task` | move `{session_id}` into this project |
| `PATCH /api/sessions/:id` | `{"worktree_offer": ""}` puts the offer away |

## Checks

`worktrees_test.go` in `store`, `worktrees` and `server`, `move_test.go` in
`runner` and the providers, `worktrees.test.js` and `drag.test.js`, and
`worktrees.spec.js` in the browser. Continuing a conversation after a move was
also tried with the real Claude Code, Codex and OpenCode CLIs. It was not with
Copilot, which starts a new conversation.
