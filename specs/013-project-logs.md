# Project logs

The right-hand panel carries a **Commits** pane beside Changed for a task and
beside Project Options and Changed for a project — the history of the branch the project is on.
A branch autocomplete sits above a commit filter box. A reserved message area
below the branch holds operation results and errors; it does not show the head hash.
The autocomplete lists local branches first, then remote branches grouped by
remote name. Branches checked out in another folder lead it once there is one, and
picking one shows that folder instead of switching ([104](104-worktrees.md)). Fuzzy subsequence search ranks matches within each group, preserving
local-first ordering. Remote entries show `remote/branch`; symbolic remote HEAD
refs are excluded. Selecting a local branch runs Git switch. Selecting a remote
branch fetches it and creates a same-name local tracking branch, or switches to
the existing local branch and syncs fast-forward only. After successful sync,
the local branch tracks the selected remote branch. For a narrow fetch configuration,
selection adds that branch's fetch mapping so future pulls resolve its upstream.
Divergence is reported in the pane without overwriting local commits. Local
changes come along, as described under **Switching with local changes**.

To its right, buttons with tooltips fetch remote branches (refresh), pull (down
arrow), push (up arrow), and clean merged branches (brush). Fetch refreshes and
prunes remote refs, including when HEAD is detached, even with narrow fetch
configurations. The picker uses cached refs; routine log refreshes do not make
network requests. Pull is fast-forward only. Push sends only HEAD to the current
branch's configured upstream. It checks the live remote: an unset upstream or
an upstream branch deleted remotely opens **Push branch to origin?**, offering
**Push to origin** or **Cancel**. Confirm pushes only that branch to origin with
the same name and sets its upstream. Cancel or dismiss sends nothing. A push
rejected because the remote branch has commits HEAD lacks (as after a local
rebase) opens **Force push branch?**. Force push uses `--force-with-lease`
pinned to the remote tip read after the rejection, so commits pushed since are
never overwritten; that push fails and the next push asks again. Cancel or
dismiss shows Git's rejection as the error. Divergence is detected by ancestry,
not Git's message, so translated Git output still works. Missing
origin and remote connection errors are reported in the pane. Confirmation for
a branch no longer checked out is rejected.
Controls are disabled while an action runs. Remote Git commands have a
two-minute timeout. After Git exits or the timeout expires, the server waits
at most one second for inherited output pipes to close. A push that Git
reports as successful still succeeds if a helper leaves a pipe open.
The log, changes, and tree refresh afterward.
Spinners and busy controls track Git requests, including failures, rather than
the follow-up refreshes. Cleanup checks remote branches directly after local
cleanup; no workspace read delays that check. Its busy state ends when the
remote check answers.

## Switching with local changes

Git carries uncommitted changes itself when the edited files are the same on both
branches. When it refuses, the server stashes changed and untracked files,
switches, restores them and drops the stash. The pane says so. The staged and
unstaged split is kept when Git can restore it; otherwise everything comes back
unstaged and the message says that. The user's own stashes are not touched.

If the restored changes conflict, the server first puts everything back: the
original branch or detached commit, the staging split, untracked files, and a
target branch that was created or fast-forwarded on the way. Then **Local changes
conflict** lists the files and offers **Cancel** or **Switch & solve conflicts**.
No state is held while it is open, so Cancel, dismissing it or closing the app
needs no cleanup. An untracked file that the target branch also has, with other
content, is a conflict like any other.

**Switch & solve conflicts** switches again and has the merge conflict model
([069](069-automatic-action-models.md)) edit the conflicted files, for at most ten
minutes. The server checks that no conflict or marker is left. The result is
uncommitted and unstaged. The stash with the original changes is kept, since it is
their only other copy, and the message names it. If solving fails, everything is
put back and the error is shown. If other files were edited meanwhile, going back
would lose those edits, so nothing is undone and the error names the stash.
A stash left by an app exit during a switch is called `agenttik: switching from X
to Y`.

Any other refusal, such as a branch checked out in another worktree, restores the
changes on the original branch and shows Git's error. Detection never reads Git's
messages, which may be translated. Checkout commit and Pull do not stash.

## Merge and rebase

Below the current branch selector, a **Merge / rebase** disclosure starts collapsed.
Expanding it shows the operation and destination selectors, a right-aligned action
button, and the help text. The operation selector reads **merge into** or
**rebase onto**, followed by a destination autocomplete. Every other local branch
is selectable; neither side is restricted to main/master. The four-point sparkle
button reads **Merge & solve conflicts** or **Rebase & solve conflicts**. A tooltip on
the button explains temporary stashing and AI conflict resolution using the model
in Settings → Models. Help text below identifies which branch changes.

Merge checks out the destination and merges the selected source into it. Rebase
keeps the source checked out and replays its commits onto the destination,
rewriting the source only. Both automatically stash changed and untracked
files, then restore them in the resulting checkout without confirmation. Staged
and unstaged changes retain their original split, including partially staged
files; untracked files remain untracked.
The button tooltip includes “Changed files will be stashed temporarily.”
Paused operations retain their stash across retries and app restarts; completion,
abort, and failures before an operation starts restore it automatically. If
restoration conflicts, the error identifies the retained stash for manual recovery.
Existing user stashes are preserved. Git refuses destinations checked out in another worktree.
Clean operations run without a model. Nothing pushes.

Conflicts use the saved automatic-action model (see [069](069-automatic-action-models.md)).
The model gets an isolated workspace request to inspect and edit conflict paths.
The server stages those paths and continues Git itself. It verifies unchanged HEAD
and operation metadata, no unrelated edits, no remaining conflict markers, and no
unstaged edits before continuing. Rebases repeat this for each conflicted commit.
Each request allows ten minutes of resolution and at most 100 conflict rounds;
individual Git commands are bounded too. Model errors and timeouts leave Git's
operation available for recovery instead of reporting success.

An in-progress merge/rebase replaces the operation controls with **Retry solving
conflicts** and **Abort**. These also appear after reopening the pane. Retry can
continue a manually staged resolution; Abort uses Git's normal abort behavior.
Controls are disabled while a request runs. Branch, staging and commit requests
share a checkout lock across windows; this does not lock out external Git tools.

Cleanup immediately deletes local branches whose tips are ancestors of either
local main or local master. It preserves main, master, the current branch,
and every branch checked out in another worktree. If neither local base exists,
no local branches are deleted. The pane reports deleted names or that no local
branches qualified. Squash merges are not ancestry merges.

After local cleanup, Git fetches and prunes heads from each configured remote.
Branches merged into that same remote's main or master appear in a confirmation
dialog. Remote main, master, and HEAD are excluded. Cancel or dismiss keeps all
remote branches; local cleanup has already completed. Confirm deletes all listed
branches from their remotes. The server fetches and validates the entire selection
again before deletion, and explicit tip leases reject concurrent branch updates.
Newly eligible branches require another confirmation. Deletion errors report any
branches already removed. Fetch failures leave local cleanup intact and show an
error. Remotes with different fetch and push destinations are rejected because
the fetched history cannot safely establish eligibility at the push destination.

A row is the commit subject with a small `[N]` chip for affected files, and
under it, in grey, what identifies it:

```
Read the subscription allowance each CLI reports [7]
1323b7ae · Pau Sanchez · 2026-09-09 16:46
```

Hovering the commit subject shows the full commit message, including its body
and paragraph breaks, in a native tooltip in both simple and graph views.

The hash is abbreviated to eight characters. The date is `YYYY-MM-DD HH:MM`,
formatted by git in the zone the commit was made in — git knows that offset
and the browser does not. That line wraps rather than truncating in a narrow
panel; hiding half of it is worse than using two lines.

The current checkout's commit has a primary background and left border in both
views. Branch names appear as primary chips on a separate, wrapping line below
the metadata in both views; no branch name appears beside the date.

The **Show commit graph** toggle beside the filter defaults off and stays selected
while navigating within the app. Simple mode shows the current branch history.
Graph mode includes local branches, remote branches and tags, ordered with children
before parents. Colored lines and square nodes show ancestry, splits and merges;
merge nodes are hollow. Lines continue beside expanded files. Branch heads and tags
appear on the chip line in both views: branches use primary, tags secondary.
Secondary uses violet, or pink when the primary accent is violet.
Annotated and lightweight tags are supported; symbolic remote aliases are omitted.

Counts include additions, modifications, deletions, renames and binary files.
Merge counts, expanded files and diffs compare against the first parent. Empty
commits show `[0]`. Counts come from a single batched log, without requests per row.

Typing filters what has already been fetched, with the same subsequence match
the Tree pane uses, against subject, author and hash as one string — so a hash
prefix, a name, or the words of a message all reach the same commit. Only the
subject is highlighted, so letters that matched the author do not light up
arbitrary characters in the title. Simple search ranks by match score; graph
search preserves topology and connects visible ancestors through hidden commits.

Clicking a row expands the files that commit touched, each with its status
letter and its own `+`/`−` counts. Clicking a file opens it as a tab, showing
that commit's diff.

Commits with more than 1,000 files initially render only the first 250 files.
The **See 250 more** button adds 250, then offers 500 more, then 1,000 more
per click until all files are visible. The last button shows the remaining
count and disappears after those files are shown. File order is preserved.
Reopening a commit starts from the initial batch; commits with at most 1,000
files show the full list immediately. The full file response is still fetched
and cached once; only the visible prefix is rendered to keep opening large
commits responsive.

Right-clicking a file in Changed or in an expanded commit offers **Show in
tree**. That switches the left sidebar to Tree, clears any Tree filter, opens
the folders above the file, selects and scrolls to its row, and opens the
working-tree file in the editor.

Right-clicking a commit row offers **Copy hash**, **Checkout commit** and
**Add tag…** in both views. Add tag opens a dialog for the name and creates a
lightweight tag on that commit; it does not touch the checkout. The menu also
offers **Push branch X to origin** for each local branch and **Push tag Y to
origin** for each tag on the commit. Each pushes only that ref to origin under the
same name; a branch without an upstream gets origin's. Rejections, such as a
remote branch that moved on, appear as the pane error and are never forced.
Remote branch chips get no push item. **Delete tag Y** removes that local tag at
once, without a dialog; a copy already pushed stays on the remote. Tag, delete
and push items are disabled while a request runs. Checkout switches to that commit with a detached HEAD and refreshes the
log, changes and tree. It uses Git's normal local-change checks; conflicts appear
in the pane. The branch selector shows **detached** and can switch back to a local
branch. Checkout is disabled while a request or merge/rebase is in progress.
Right-clicking one of its expanded files also offers **Show in tree** — that file
belongs to the commit. One menu serves the whole list rather than one per row,
which would be 500 of them for a full log: the row under the pointer is read
off the event on its way to the trigger, and a click that reaches no row leaves
the items greyed rather than copying or showing whatever was aimed at last.

## Commit file tabs

A commit's file reuses the ordinary file tab, with the revision in its id, so
the same path can be open once for a commit and once for the working tree. It
is fixed to `Diff`: there is nothing to edit in a revision already made, and
its text is not what is on disk, so offering Edit or Preview would only show
the wrong thing. The header carries `@ <hash>` and the status bar says
`committed` instead of `read only`. The tab is saved and restored like any
other, revision included.

## HTTP

| Method | Path | Answers |
|---|---|---|
| GET | `/api/projects/:id/log?limit=&graph=` | `{branch, branches[], remoteBranches[{remote,branch,tip}], head, operation, commits[]}` — up to 500 commits in topological order; graph includes all branch/tag histories; picker refs have empty `tip` |
| POST | `/api/projects/:id/branches/:action?repo=` | `{branch, target?}`; switch/pull/push/fetch return 204; switch optionally accepts `remote` to fetch and sync a local tracking branch, and returns `{message}` after stashing local changes or `{conflicts[]}` when they conflict and nothing was switched, where `resolve:true` has the model solve them; push returns `{confirmPush:true}` when confirmation is needed, and accepts `setUpstream:true` to publish to origin; a diverged push returns `{confirmForce:true,remote,tip,error}`, and `force:<tip>` force pushes with that lease; fetch also accepts an empty branch; checkout accepts `{hash}` and returns 204; tag accepts `{hash,name}` and returns 204; delete-tag accepts `{name}`, deletes that local tag and returns 204; push-tag and push-branch accept `{name}`, push that ref to origin and return 204; clean returns `{deleted[]}`; check-remote returns `{remotes[{remote,branch,tip}]}`; clean-remote accepts `{branch,remotes[]}` and returns `{deleted[],error?}`; merge/rebase/continue/abort return `{message}` |
| GET | `/api/projects/:id/commit?hash=` | `{hash, files[{path,status,additions,deletions,binary}]}` |
| GET | `/api/projects/:id/commit/diff?hash=&path=` | the same `{path, diff, partial}` a working-tree diff answers |

Each commit includes `hash`, `subject`, `message` (full subject and body), `author`, `date`, `parents[]`,
`branches[]`, `tags[]` and `fileCount`. The log is one `git log --name-only` with
a record-separated pretty format and first-parent merge diffs; the file count is
the number of paths listed. `--shortstat` would read every changed blob to count
lines the row never shows, which takes seconds on repositories with large files. One
`for-each-ref` call attaches branch and tag names. The file
list is `git show --numstat` plus `--name-status`, which override each
other and so cannot be one call. A commit's files are fetched once per commit
— history does not change underneath — and the whole log is re-read on watched
filesystem changes and when a turn ends. Branch switches during a task or in a terminal update the current
branch, available branches and history without reopening the pane.

`hash` is matched against `^[0-9a-fA-F]{4,40}$` rather than merely escaped: anything else could
be read as a flag. Switch accepts only validated, existing local branch names.
Checkout accepts only a validated commit hash and also works from a detached HEAD.
Tag names must pass `git check-ref-format` and not start with `-`; delete-tag, push-tag and
push-branch accept only refs that exist locally. None of the four depends on
the current branch.
Other branch actions reject requests if the current branch no longer matches.
Paths go through the same `resolveInRoot` check as every other file route. A folder that is not a repository, and one with no commits
yet, both answer with an empty log rather than an error.

A rename's destination is the file that exists, and git writes the pair either
whole (`old => new`) or factored (`dir/{a => b}/file`) with either side
possibly empty — `web/{ui => }/index.html` is a move up one level. The
destination is cleaned rather than concatenated; without that it reads
`web//index.html`, matching neither the file on disk nor the path
`--name-status` reports its status letter under.
