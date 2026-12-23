# Workspace repositories

The right inspector is titled **Workspace**. The left sidebar contains
Projects and Tree, with project rows as its project selector.

`GET /api/projects/:id/repositories` returns sorted project-relative repository
paths (`.` for the root). Discovery walks directories, skips `skipDirs`, and
does not follow symlink directories. A `.git` directory or worktree file marks
a repository, including nested checkouts. A worktree of the project's own
repository kept inside its folder is left out: the branch list shows it
([104](104-worktrees.md)). Discovery runs when refreshing the
workspace; no repository records or clone metadata are stored.

The right header shows a Git repository dropdown only when this list contains
more than one entry. Its search box fuzzy-matches repository paths in the
browser, best match first. One repository is used automatically. Zero entries
leave the Git panes empty.

Each active task keeps its selected repository for the current app session,
including when its context tab is replaced or another project is opened. A
task starts with the project page's selection or the first repository. It
falls back to the first repository if its selection is missing when the list
is refreshed. Archiving or deleting a task clears its selection.

Switching tasks within a project reuses its repository list and Tree.
Changing the selected repository clears the previous Git results and loads
Changed and Commits for the new selection. Late responses from another project
or repository cannot replace those lists.

Changes, log, and commit endpoints accept `repo`, bounded to the project folder
and checked for a Git root. Changed and commit file paths remain relative to
the whole project. Diff and image endpoints find the nearest enclosing Git
root from that path, so already-open file tabs retain their repository when
the header selection changes. Tree and task working directories use the full
project folder.

Validation: server tests cover discovery, worktrees, scoped changes/history,
commit file paths, diffs, and rejected paths; browser tests cover header
placement, multiple repositories within one project, restoring the repository
per task, and hiding the selector for single-repository projects.
