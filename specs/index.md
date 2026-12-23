# Specs index

Each file describes the design as it stands. When behaviour changes the file is
rewritten, not appended to, so there is no history here — `git log` is the
history. Vocabulary follows [038](038-task-naming.md): **task** for the thing on
screen, **session** for the row, the route or the CLI flag.

## The whole app

| Doc | What it covers |
|-----|----------------|
| [068](068-quick-start-tour.md) | Quick Start Tour, first agent, practice repo, queues and local commits |
| [067](067-local-profiles.md) | Local profiles, project moves, local models, shared providers, profile switching |
| [085](085-remote-profiles.md) | Remote profiles, live activity, sign-in, discovery, local and public addresses, and finding a moved machine |
| [100](100-flat-view.md) | Flat view of every local and remote profile, merged lists and stream, and the orchestrator over all of them |
| [099](099-mobile-app.md) | Android and iOS remote client: discovery, sign-in, trusted keys, and reconnecting on any known address |
| [094](094-trusted-machines.md) | Machine keys, automatic sign-in to remotes, and the trusted list in Server settings |
| [096](096-screen.md) | Screen viewing, sound and control, adaptive bitrate, VP8/VP9 and Opus encoding, and the agent screen API |
| [097](097-speech-input.md) | Microphone dictation, first-use models, Whisper choices and optional transcript correction |
| [066](066-private-mode.md) | Temporary instances and cleanup on exit |
| [065](065-opencode-subscription.md) | OpenCode Go, optional CLI, direct coding turns and provider policy review |
| [064](064-remote-connections.md) | Remote connections, server names, discovery and login |
| [063](063-staging.md) | Changed files, staging, persistent commit drafts and message generation |
| [060](060-desktop-tray.md) | Close to tray, show/hide shortcut, local pulse and remote activity badge |
| [001](001-architecture.md) | Process model, packages, request flow |
| [002](002-data-model.md) | SQLite schema, upgrade safeguards, metrics, storage location |
| [078](078-api-providers.md) | API keys, eight services, shared connections and local model visibility |
| [077](077-direct-api-runtime.md) | Shared API coding loop, project instructions, detected tools and permissions |
| [003](003-providers.md) | Provider interface, desktop CLI discovery, invocation, event mapping |
| [004](004-ui.md) | Layout, panels, appearance modes, persistent Tree navigation, shortcuts, HTTP API |
| [073](073-terminals.md) | Project terminal tabs, batched output, silent history replay, and a touch key row |
| [056](056-pasted-images.md) | Clipboard images, transcript previews, zoomable viewer and storage |
| [055](055-mobile-layout.md) | Phone navigation, drawers, touch controls and viewport sizing |
| [005](005-testing.md) | The three test layers and how they are isolated |
| [080](080-analytics.md) | Usage cost estimates, provider/model/effort breakdowns, date windows |
| [081](081-macos-integration.md) | macOS menu bar, dark appearance, About, runtime icon, Dock reopen and Quit |
| [079](079-ui-performance.md) | Interaction benchmarks, archive memory, editor rendering, long Changed lists, Go to file, the Linux GPU check and desktop idle/streaming CPU |
| [052](052-launch-budget.md) | 1.5-second cold/warm UI gate, concurrent reads, and deferred data |

## Projects and tasks

| Doc | What it covers |
|-----|----------------|
| [006](006-sidebar-ordering.md) | Sidebar ordering, drop previews and cancellation, archiving, and Tree placement |
| [007](007-task-closing.md) | Closing, archiving, restoring, and deleting a task |
| [008](008-project-workspaces.md) | Per-project tab strips, the context tab, what a letter and a click open |
| [021](021-stop-active-tasks.md) | Stopping an active or scheduled task from the sidebar |
| [025](025-blank-task-reuse.md) | Starting a task lands on an untitled one wherever it is |
| [030](030-project-tasks.md) | Open tasks, backend archive pages, filters and on-demand project panes |
| [057](057-smart-search.md) | Backend Bekko task search, shared cache, progress and time filters |
| [038](038-task-naming.md) | What a task is called, on screen and on the wire |
| [040](040-editable-project-path.md) | Repointing a project at a moved folder, by typing or by browsing |
| [041](041-project-archiving.md) | Putting a project away without deleting it, and the Settings list it waits in |
| [042](042-sidebar-project-rows.md) | Project insertion, the rule between projects, and the letter that folds one |
| [054](054-orchestrator-project.md) | Pinned orchestrator, on by default, saved instructions and live cross-project control |
| [053](053-workspace-repositories.md) | Right Workspace header and repository selection within the current project |
| [049](049-project-creation-modes.md) | Adding a project on a folder, or on a base folder of repositories cloned into it |
| [051](051-task-outcomes.md) | What an archived task came to, written from its last reply and drawn under its row |
| [098](098-task-flags.md) | Star, warning and danger marks on tasks, cycled from the dot, leading the archive |
| [103](103-task-age.md) | Grey titles and age labels on sidebar tasks left alone for two days |
| [104](104-worktrees.md) | Git worktrees: looking inside, sidebar rows, new and removed folders, moving a task between them |
| [061](061-hidden-projects.md) | Temporarily hiding projects and restoring them to their saved sidebar position |
| [062](062-pinned-prompts.md) | Saved prompts, manual runs and explicit editing |

## Prompting and turns

| Doc | What it covers |
|-----|----------------|
| [009](009-model-picker.md) | Cross-provider model and favourite selection |
| [010](010-working-indicator.md) | Live turn progress and the finished-turn summary line |
| [011](011-prompt-bar-usage.md) | Fuzzy models, context ring, every subscription window |
| [012](012-task-queue.md) | Queued prompts, current task priority, project order, editing, deletion and Pause/Resume |
| [082](082-tool-approvals.md) | Tool approvals, run modes, allowing a command, tool or all for the task, async questions, and saved answers |
| [083](083-background-tasks.md) | Background shells and subagents kept in conversation order with status and running time |
| [020](020-task-titles.md) | Instant first-line title, refined by an isolated small model |
| [024](024-instant-prompt-echo.md) | Drawing sent and queued prompts on the keypress |
| [028](028-scheduled-jobs.md) | Interval and calendar schedules, queued runs, duplicate guards and finish conditions |
| [033](033-prompt-model-picker.md) | Model picker groups, search and favourites settings shortcut |
| [045](045-provider-outage-retry.md) | Going on by itself after a connection failure, an outage or the 5-hour limit, ahead of the project queue |
| [047](047-project-prompt.md) | The standing prompt a project puts in front of every conversation's first |
| [101](101-modes.md) | Reusable modes: project links, per-task choice before the first prompt, Claude subagents |

## Reading the transcript and the files

| Doc | What it covers |
|-----|----------------|
| [088](088-binary-files.md) | Binary hex preview, byte replacements and save limits |
| [089](089-csv-preview.md) | CSV separator detection, table columns and three-click sorting |
| [090](090-turn-outputs.md) | Reports, charts and tables a turn presented, drawn under its reply |
| [091](091-page-annotations.md) | Commenting on elements of previewed pages into the task's prompt |
| [092](092-threads.md) | Side threads on text or circled image areas, forked context, opening one as a task |
| [087](087-large-files.md) | Large text editing, plain rendering and latency checks |
| [076](076-tab-scroll.md) | Scroll positions for every open tab, file modes, transcripts and terminals |
| [075](075-page-find.md) | Find in the current page or text file, match navigation and shortcuts |
| [013](013-project-logs.md) | Commits, local/remote branches, push confirmation, graph, checkout, switching with local changes, and diffs |
| [014](014-transcript-messages.md) | Human-message navigation, compact sticky prompts, timestamps, copying and editing |
| [093](093-long-transcripts.md) | Deferred message rendering, retained memory and long-history benchmarks |
| [016](016-file-tab-reuse.md) | The temporary file tab a click reuses |
| [019](019-file-watching.md) | Tree and Changed following the disk as it moves |
| [022](022-transcript-file-links.md) | Web links and local file opening, tree reveal and copying in transcripts and previews |
| [023](023-tool-call-groups.md) | Collapsing a run of tool calls to its latest |
| [026](026-image-preview.md) | Previewing images, zooming, panning, stepping through a folder, and image diffs |
| [086](086-html-preview.md) | Sandboxed HTML with scripts, local assets, data files and preview tokens |
| [058](058-font-preview.md) | Font samples, custom text, size controls and glyph squares |
| [081](081-video-preview.md) | Video and audio player controls, ranged streaming and ffmpeg conversion |
| [102](102-pdf-preview.md) | PDF viewing, page navigation and zoom |
| [059](059-file-information.md) | File byte sizes, image dimensions and color depth in the central header |
| [027](027-ignored-files-in-the-tree.md) | Alphabetical Tree listings up to a 200,000-entry cap, ignored files gray |
| [046](046-tree-file-actions.md) | Tree file actions, renaming from tabs and Changes, copying paths and adding paths to prompts |
| [095](095-tree-file-drop.md) | Copying desktop files into the Tree by drag and drop, locally and on remotes |
| [048](048-open-in-system-browser.md) | Opening projects, Tree rows and linked files or folders on the desktop |

## Settings, shell and packaging

| Doc | What it covers |
|-----|----------------|
| [072](072-about.md) | About and Troubleshooting: identity, license and local error reports |
| [015](015-settings-shortcuts.md) | Settings, shared client shortcuts, Command Palette and file search |
| [017](017-general-settings.md) | General: prompt keys, project folding, insertion order, and database info |
| [018](018-readme-icon.md) | README, private demo screenshots, and the shared app icon |
| [029](029-desktop-proxy-logging.md) | Why the window logged broken pipes, and the abort it recovers instead |
| [032](032-single-tab-close-shortcut.md) | Ctrl+W closes one active tab, including when held |
| [037](037-cross-platform-releases.md) | Cross-platform releases, macOS app bundles, stripping and UPX compression |
| [039](039-single-instance.md) | One app per data directory, and the window a second launch raises |
| [043](043-exposed-server.md) | Serving the window's UI to a browser too, on a chosen host and port, behind an optional password and code |
| [084](084-quick-tunnel.md) | Public trycloudflare.com address with a built-in tunnel client, kept across restarts, SSE carried over websockets |
| [044](044-command-line.md) | Long options, `--init`, `--help`, and the version a release tag builds in |

## Providers

| Doc | What it covers |
|-----|----------------|
| [031](031-copilot-subscription.md) | GitHub Copilot CLI tasks and account quota |
| [034](034-claude-update-retry.md) | Retrying Claude Code startup during a self-update |
| [035](035-missing-work-dir.md) | Reporting a renamed or deleted project folder as itself |
| [036](036-copilot-model-list.md) | Asking the Copilot CLI which models the account has |
| [050](050-subscription-accounts.md) | A work and a personal subscription on one machine, named wherever a model is picked |

## Status

Claude Code and GitHub Copilot are exercised end to end: they stream into the
transcript, record per-turn token metrics, report their context window and
subscription allowance, and resume across turns. Codex is implemented against
the current CLI and generated app-server contracts, including root/child token
accounting, and its app-server allowance query answers live, but no live
subscription turn has ever been run through it.

Multiple subscriptions per provider ([050](050-subscription-accounts.md)) are
exercised end to end against the fake provider, and each real CLI's directory
mechanism was verified on the machine this was built on, but no live turn has
been run on a *second* real subscription — doing so needs a second paid
account.

`go test ./...`, `go vet ./...`, the UI build and the web unit tests pass, and
the browser suite covers phone and desktop. The queue test is sensitive to
timing under load, and so is the cold-startup budget when the whole suite runs
in parallel. See [005](005-testing.md).

Terminals ([073](073-terminals.md)) are exercised against real shells in the Go
tests and in a browser. Only the Unix pseudo-terminal has been run: the Windows
ConPTY path is implemented and compiles, but no terminal has been opened on
Windows.

Task outcomes ([051](051-task-outcomes.md)) are exercised against the fake
provider — the archive writes the line, a restore drops an answer still in
flight — and against a real one only by hand, since a live small-model request
spends a real subscription.

[review-notes.md](review-notes.md) lists what these specs and the code still
disagree about, for a human to settle.

- [069 Automatic action models](069-automatic-action-models.md) — defaults and model overrides for conflicts and commit messages.

- [070 Automatic updates](070-automatic-updates.md) — daily release checks, ignored versions and installation on quit.

- [071 Troubleshooting](071-troubleshooting.md) — local error reports in About, native Linux crash capture, and the macOS idle CPU/memory loop and its measurements.

- [074 Task attention](074-task-attention.md) — unread cues, missed completions, and three-second acknowledgement.
