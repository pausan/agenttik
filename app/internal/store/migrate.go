package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// migrations run in order. Append only; never edit a released step.
var migrations = []string{
	`
CREATE TABLE projects (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL,
    path       TEXT    NOT NULL UNIQUE,
    created_at INTEGER NOT NULL
);

CREATE TABLE sessions (
    id                  TEXT    PRIMARY KEY,
    project_id          INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    title               TEXT    NOT NULL DEFAULT '',
    provider            TEXT    NOT NULL,
    provider_session_id TEXT    NOT NULL DEFAULT '',
    model               TEXT    NOT NULL,
    effort              TEXT    NOT NULL DEFAULT '',
    permission          TEXT    NOT NULL DEFAULT 'workspace',
    source              TEXT    NOT NULL DEFAULT 'agenttik',
    status              TEXT    NOT NULL DEFAULT 'idle',
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL,
    last_active_at      INTEGER NOT NULL
);
CREATE INDEX idx_sessions_project ON sessions(project_id, last_active_at DESC);
CREATE INDEX idx_sessions_active  ON sessions(last_active_at DESC);

CREATE TABLE turns (
    id                 INTEGER PRIMARY KEY,
    session_id         TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    model              TEXT    NOT NULL,
    effort             TEXT    NOT NULL DEFAULT '',
    started_at         INTEGER NOT NULL,
    ended_at           INTEGER,
    input_tokens       INTEGER NOT NULL DEFAULT 0,
    output_tokens      INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens  INTEGER NOT NULL DEFAULT 0,
    cache_write_tokens INTEGER NOT NULL DEFAULT 0,
    cost_usd           REAL    NOT NULL DEFAULT 0,
    status             TEXT    NOT NULL DEFAULT 'running',
    error              TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX idx_turns_session ON turns(session_id, id);

CREATE TABLE messages (
    id         INTEGER PRIMARY KEY,
    session_id TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    turn_id    INTEGER,
    role       TEXT    NOT NULL,
    content    TEXT    NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX idx_messages_session ON messages(session_id, id);

CREATE TABLE starred_models (
    provider   TEXT    NOT NULL,
    model      TEXT    NOT NULL,
    effort     TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (provider, model, effort)
);
`,
	`
-- A session can be ticked off. Done sessions leave the project views and stay
-- in the Sessions list, so position only ever orders the ones still open.
ALTER TABLE sessions ADD COLUMN done_at  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_sessions_order ON sessions(project_id, position, last_active_at DESC);

-- The size of the last prompt the provider actually sent, which is what the
-- context gauge compares against the model's window. Unlike the token columns
-- next to it this is not a sum: a turn with twenty tool calls sends twenty
-- prompts, and only the last one describes the context in use now.
ALTER TABLE turns ADD COLUMN context_tokens INTEGER NOT NULL DEFAULT 0;
	`,
	`
-- Projects follow the order set in the sidebar. As with sessions, 0 leaves a
-- newly created project ahead of a manually ordered list.
ALTER TABLE projects ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_projects_order ON projects(position, name);
	`,
	`
-- Queued prompts wait for the project runner. They are separate from turns
-- because a turn only exists once a provider is actually started.
CREATE TABLE queued_messages (
    id         INTEGER PRIMARY KEY,
    session_id TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    prompt     TEXT    NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX idx_queued_messages_session ON queued_messages(session_id, id);
	`,
	`
-- The window the provider says it ran the model in. The static per-model
-- figure is only a guess: the same alias runs in a 200k or a 1M variant, and
-- --autocompact moves the ceiling again. Like context_tokens next to it this
-- is not a sum; the newest turn that reported one describes the gauge now.
ALTER TABLE turns ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0;
	`,
	`
-- The subscription allowance a provider volunteered during the turn, stored as
-- the JSON the API serves. Claude Code only names its buckets on a
-- rate_limit_event line mid-turn, so a reading has to be kept: without this
-- the prompt bar has nothing to show until the next turn happens to report
-- one. Like the two columns above it is never summed — the newest turn that
-- reported a reading is the reading.
ALTER TABLE turns ADD COLUMN rate_limits TEXT NOT NULL DEFAULT '';
	`,
	`
-- A schedule is a prompt plus a clock. It is not a session: no transcript, no
-- provider thread, no turns of its own — what it produces are ordinary
-- sessions. Its own table is what stops every list that reads a session from
-- having to say "unless it is a schedule".
CREATE TABLE schedules (
    id               INTEGER PRIMARY KEY,
    project_id       INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    title            TEXT    NOT NULL DEFAULT '',
    prompt           TEXT    NOT NULL,
    provider         TEXT    NOT NULL,
    model            TEXT    NOT NULL,
    effort           TEXT    NOT NULL DEFAULT '',
    permission       TEXT    NOT NULL DEFAULT 'workspace',
    every            TEXT    NOT NULL,            -- interval | day | week | month
    interval_minutes INTEGER NOT NULL DEFAULT 0,  -- the whole X hours Y minutes
    at_minute        INTEGER NOT NULL DEFAULT 0,  -- minutes past local midnight
    anchor_at        INTEGER NOT NULL,            -- fixes the weekday and the day of month
    remaining        INTEGER NOT NULL DEFAULT -1, -- -1 runs forever
    paused           INTEGER NOT NULL DEFAULT 0,
    next_run_at      INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    done_at          INTEGER NOT NULL DEFAULT 0,
    position         INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_schedules_project ON schedules(project_id, position, created_at);
CREATE INDEX idx_schedules_due     ON schedules(next_run_at);

-- One row per fire, spawned or skipped. A skip never becomes a session, so
-- without this table the gap one leaves could not be explained.
CREATE TABLE schedule_runs (
    id          INTEGER PRIMARY KEY,
    schedule_id INTEGER NOT NULL REFERENCES schedules(id) ON DELETE CASCADE,
    session_id  TEXT    NOT NULL DEFAULT '',
    status      TEXT    NOT NULL,   -- running | done | error | interrupted | skipped
    started_at  INTEGER NOT NULL,
    ended_at    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_schedule_runs ON schedule_runs(schedule_id, id DESC);

-- 0 for an ordinary session. A finishing turn reads it to find the schedule
-- that started it, rather than a lookup per turn.
ALTER TABLE sessions ADD COLUMN schedule_id INTEGER NOT NULL DEFAULT 0;
	`,
	`
-- A queued prompt keeps the provider choice it was made with. A session's
-- picker remains the default for its next prompt, while each waiting prompt
-- can independently be inspected or changed before it starts.
ALTER TABLE queued_messages ADD COLUMN provider TEXT NOT NULL DEFAULT '';
ALTER TABLE queued_messages ADD COLUMN model    TEXT NOT NULL DEFAULT '';
ALTER TABLE queued_messages ADD COLUMN effort   TEXT NOT NULL DEFAULT '';
UPDATE queued_messages
SET provider = (SELECT provider FROM sessions WHERE sessions.id = queued_messages.session_id),
    model    = (SELECT model FROM sessions WHERE sessions.id = queued_messages.session_id),
    effort   = (SELECT effort FROM sessions WHERE sessions.id = queued_messages.session_id);
	`,
	`
-- A project can be put away without being deleted. An archived project leaves
-- the sidebar, the Go To list and the scheduler; its tasks, its history and
-- its position are all kept, so restoring it from Settings puts it back where
-- it was. Deleting is still the destructive one. No index: a handful of rows
-- is scanned faster than a second B-tree is read.
ALTER TABLE projects ADD COLUMN archived_at INTEGER NOT NULL DEFAULT 0;
	`,
	`
-- Whether the desktop window's server is also exposed for a browser to
-- reach, and where. One row, id fixed at 1: this is a setting, not a list.
-- Host blank and port 0 mean "never saved"; the app fills those with its own
-- default rather than keeping a second copy of it here.
CREATE TABLE server_config (
    id      INTEGER PRIMARY KEY CHECK (id = 1),
    enabled INTEGER NOT NULL DEFAULT 0,
    host    TEXT    NOT NULL DEFAULT '',
    port    INTEGER NOT NULL DEFAULT 0
);
	`,
	`
-- A queued prompt whose turn failed because the provider was away goes back
-- in the queue held until retry_at, with the failure that put it there and
-- how many attempts it has cost. Held here rather than in the runner so a
-- restart mid-outage waits its turn out instead of retrying at once, and so
-- the waiting bubble can say what it is waiting for.
ALTER TABLE queued_messages ADD COLUMN retry_at    INTEGER NOT NULL DEFAULT 0;
ALTER TABLE queued_messages ADD COLUMN retry_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE queued_messages ADD COLUMN retry_error TEXT    NOT NULL DEFAULT '';
	`,
	`
-- How many fires one schedule_runs row stands for. A run of skips collapses
-- into the most recent skip row instead of adding one per fire, so existing
-- rows — each already its own fire — backfill to 1 unchanged.
ALTER TABLE schedule_runs ADD COLUMN count INTEGER NOT NULL DEFAULT 1;
	`,
	`
-- Standing instructions for every conversation in a project: what the agent is
-- told before the first thing it is asked. Empty injects nothing.
ALTER TABLE projects ADD COLUMN prompt TEXT NOT NULL DEFAULT '';

-- The copy of that prompt this conversation was opened with, taken when it
-- accepted its first prompt. A copy rather than a lookup because the project's
-- text changes: what a conversation was actually given is not rewritten by a
-- later edit, and is what its transcript goes on showing. Empty means nothing
-- was injected. See 047-project-prompt.md.
ALTER TABLE sessions ADD COLUMN project_prompt TEXT NOT NULL DEFAULT '';
	`,
	`
-- A subscription one provider can run under: an alias to recognise it by and
-- the directory its CLI keeps that login in. agenttik stores the directory,
-- never what is inside it — the CLI signs its own calls, as it always has.
--
-- Account 0 is deliberately not a row here. It is the machine's own signed-in
-- CLI, the one every task used before this table existed and still uses when
-- nothing else is chosen, so an existing database needs no backfill and a
-- fresh one needs no seed. See 050-subscription-accounts.md.
CREATE TABLE provider_accounts (
    id         INTEGER PRIMARY KEY,
    provider   TEXT    NOT NULL,
    alias      TEXT    NOT NULL,
    home       TEXT    NOT NULL,            -- the CLI config dir, never a credential
    is_default INTEGER NOT NULL DEFAULT 0,  -- what a new task starts on; none means account 0
    created_at INTEGER NOT NULL
);
-- Two subscriptions of one provider cannot share a name, since the name is
-- how they are told apart everywhere they are offered.
CREATE UNIQUE INDEX idx_provider_accounts_alias ON provider_accounts(provider, alias);

-- Which subscription ran, or is to run. 0 is the machine's own CLI. A task
-- keeps it for the same reason it keeps the provider: an opaque thread id
-- belongs to the account that made it, and the other account cannot resume it.
ALTER TABLE sessions        ADD COLUMN account_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE schedules       ADD COLUMN account_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE queued_messages ADD COLUMN account_id INTEGER NOT NULL DEFAULT 0;
	`,
	`
-- The exposed server's optional lock: a password and an authenticator seed,
-- checked in front of the extra listener only — the window's own loopback
-- connection never sees it. Blank means never set, and an enabled flag with
-- either of them blank opens for nobody rather than for everybody.
ALTER TABLE server_config ADD COLUMN auth_enabled  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE server_config ADD COLUMN password_hash TEXT    NOT NULL DEFAULT '';
ALTER TABLE server_config ADD COLUMN totp_secret   TEXT    NOT NULL DEFAULT '';
	`,
	`
-- What a finished task turned out to be: one line written from its last reply
-- when it is archived, drawn under the row in the project's task list. Blank
-- means never summarised, which is every task archived before this column
-- existed and every one whose provider had nothing to summarise.
ALTER TABLE sessions ADD COLUMN summary TEXT NOT NULL DEFAULT '';
	`,
	`
-- Token totals belong to a task, which can contain many main-agent model
-- calls and delegated child-agent calls. Providers that expose the identity
-- of those calls fill this partition; usage_breakdown distinguishes a known
-- zero from historical and provider usage that cannot be attributed.
ALTER TABLE turns ADD COLUMN main_input_tokens           INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN main_output_tokens          INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN main_cache_read_tokens      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN main_cache_write_tokens     INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN subagent_input_tokens       INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN subagent_output_tokens      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN subagent_cache_read_tokens  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN subagent_cache_write_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN subagent_count              INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN usage_breakdown             INTEGER NOT NULL DEFAULT 0;

-- Existing context_tokens predate agent identity: Codex filled them from a
-- task aggregate and Claude could leave a child prompt there. Preserve those
-- raw records, but only a newly confirmed root prompt is eligible for the
-- main-context gauge.
ALTER TABLE turns ADD COLUMN context_is_main INTEGER NOT NULL DEFAULT 0;
	`,
	`
-- One optional app-wide project, independent of its name and folder.
ALTER TABLE projects ADD COLUMN kind TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_projects_orchestrator ON projects(kind) WHERE kind = 'orchestrator';

-- Saved options survive deleting the project and its task history. While
-- the project exists its own fields are authoritative. No machine address
-- or executable path belongs in these preferences.
CREATE TABLE orchestrator_config (
    id     INTEGER PRIMARY KEY CHECK (id = 1),
    name   TEXT NOT NULL,
    path   TEXT NOT NULL,
    prompt TEXT NOT NULL
);
	`,
	`
CREATE TABLE general_config (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    new_item_position TEXT NOT NULL DEFAULT 'top' CHECK (new_item_position IN ('top', 'bottom'))
);
INSERT INTO general_config (id) VALUES (1);
	`,
	`CREATE TABLE desktop_config (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    close_to_tray INTEGER NOT NULL DEFAULT 0,
    toggle_shortcut TEXT NOT NULL DEFAULT 'Ctrl+Shift+A'
);
INSERT INTO desktop_config (id) VALUES (1);`,
	`
-- Hiding is a reversible visibility choice, not project archiving. Keep the
-- row index from the visible sidebar so restoring can put it back where it
-- was even after the remaining projects have been reordered.
ALTER TABLE projects ADD COLUMN hidden_at      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE projects ADD COLUMN hidden_position INTEGER NOT NULL DEFAULT 0;
`,
	`
-- A favourite spends one subscription, so that subscription is part of the
-- combination. Position is explicit because Settings can reorder the list.
-- Existing favourites belong to the system subscription, which is the only
-- subscription they could name before this migration.
ALTER TABLE starred_models RENAME TO starred_models_old;
CREATE TABLE starred_models (
    provider   TEXT    NOT NULL,
    account_id INTEGER NOT NULL DEFAULT 0,
    model      TEXT    NOT NULL,
    effort     TEXT    NOT NULL DEFAULT '',
    position   INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (provider, account_id, model, effort)
);
INSERT INTO starred_models (provider, account_id, model, effort, position, created_at)
SELECT provider, 0, model, effort, created_at, created_at FROM starred_models_old;
DROP TABLE starred_models_old;

-- One row hides either a subscription/provider group (model is empty) or one
-- model inside it. Keeping only hidden rows makes visible the default for old
-- databases and for models a provider adds later.
CREATE TABLE hidden_model_choices (
    provider   TEXT    NOT NULL,
    account_id INTEGER NOT NULL DEFAULT 0,
    model      TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (provider, account_id, model)
);
`,
	`
CREATE TABLE action_models (
    action TEXT PRIMARY KEY,
    provider TEXT NOT NULL,
    account_id INTEGER NOT NULL DEFAULT 0,
    model TEXT NOT NULL,
    effort TEXT NOT NULL DEFAULT ''
);
`,
	`
CREATE TABLE server_identity (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    name TEXT NOT NULL CHECK (length(trim(name)) >= 3)
);
INSERT INTO server_identity (id, name) VALUES (1, 'agenttik-' || lower(hex(randomblob(4))));
`,
	`ALTER TABLE server_config ADD COLUMN totp_disabled INTEGER NOT NULL DEFAULT 0;`,
	`CREATE TABLE system_account_names (provider TEXT PRIMARY KEY, alias TEXT NOT NULL);
CREATE TABLE shared_accounts_migrated (id INTEGER PRIMARY KEY CHECK (id = 1));`,
	`ALTER TABLE turns ADD COLUMN provider TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN account_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN attribution_inferred INTEGER NOT NULL DEFAULT 1;
UPDATE turns SET provider = (SELECT provider FROM sessions WHERE id = session_id),
    account_id = (SELECT account_id FROM sessions WHERE id = session_id);
CREATE INDEX idx_turns_started ON turns(started_at);`,
	`ALTER TABLE turns ADD COLUMN estimated_cost_usd REAL NOT NULL DEFAULT 0;
ALTER TABLE turns ADD COLUMN cost_estimate_basis TEXT NOT NULL DEFAULT '';`,
	`ALTER TABLE general_config ADD COLUMN approval_mode TEXT NOT NULL DEFAULT 'timeout';
ALTER TABLE general_config ADD COLUMN approval_timeout INTEGER NOT NULL DEFAULT 30;`,
	`ALTER TABLE server_config ADD COLUMN tunnel_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE server_config ADD COLUMN tunnel_credentials TEXT NOT NULL DEFAULT '';`,
	`ALTER TABLE server_identity ADD COLUMN machine_id TEXT NOT NULL DEFAULT '';
UPDATE server_identity SET machine_id = lower(hex(randomblob(16)));`,
	`ALTER TABLE schedules ADD COLUMN day_interval INTEGER NOT NULL DEFAULT 1;
ALTER TABLE schedules ADD COLUMN weekday_mask INTEGER NOT NULL DEFAULT 0;`,
	// A thread is a session that answers about a passage of another one
	// without adding to it; a task spawned from a thread remembers it. See
	// specs/092-threads.md.
	`ALTER TABLE sessions ADD COLUMN parent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN anchor_message_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN anchor_quote TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN origin_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_sessions_parent ON sessions(parent_id) WHERE parent_id != '';`,
	// Machines that signed in to the exposed server with its password and
	// sign in with their key from then on. See specs/094-trusted-machines.md.
	`CREATE TABLE trusted_machines (
    public_key   TEXT PRIMARY KEY,
    machine_id   TEXT NOT NULL DEFAULT '',
    name         TEXT NOT NULL DEFAULT '',
    address      TEXT NOT NULL DEFAULT '',
    added_at     INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL
);`,
	// Whether a project's agents run tools on their own or ask first. See
	// specs/082-tool-approvals.md.
	`ALTER TABLE projects ADD COLUMN run_mode TEXT NOT NULL DEFAULT 'auto';`,
	`ALTER TABLE projects ADD COLUMN queue_paused INTEGER NOT NULL DEFAULT 0;`,
	// Whether this machine's screen may be viewed and controlled. See
	// specs/096-screen.md.
	`ALTER TABLE server_config ADD COLUMN screen_enabled INTEGER NOT NULL DEFAULT 0;`,
	// Enable sharing on every machine, including existing installations, and
	// use the same default when any server setting creates the config row.
	`ALTER TABLE server_config DROP COLUMN screen_enabled;
ALTER TABLE server_config ADD COLUMN screen_enabled INTEGER NOT NULL DEFAULT 1;`,
	`CREATE TABLE speech_config (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    model TEXT NOT NULL DEFAULT 'whistle',
    correct INTEGER NOT NULL DEFAULT 0
);
INSERT INTO speech_config(id) VALUES (1);`,
	// A task's star, warning or danger mark. See specs/098-task-flags.md.
	`ALTER TABLE sessions ADD COLUMN flag TEXT NOT NULL DEFAULT '';`,
	// A job's finish condition, checked at the start of every run. See
	// specs/028-scheduled-jobs.md.
	`ALTER TABLE schedules ADD COLUMN finish_condition TEXT NOT NULL DEFAULT '';`,
	// The flat view's own project order and hidden set, kept apart from each
	// profile's. A project is its source ("remote/profile") and its ID there.
	// See specs/100-flat-view.md.
	`CREATE TABLE flat_projects (
    source     TEXT    NOT NULL,
    project_id INTEGER NOT NULL,
    position   INTEGER NOT NULL DEFAULT 0,
    hidden_at  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (source, project_id)
);`,
	// Modes: standing instructions kept apart from any project. A project links
	// to one; a task or a schedule picks its project's (0), none (-1) or its
	// own. A task keeps the title it was opened with beside the prompt copy.
	// See specs/101-modes.md.
	`CREATE TABLE modes (
    id         INTEGER PRIMARY KEY,
    title      TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    body       TEXT    NOT NULL,
    created_at INTEGER NOT NULL
);
ALTER TABLE projects ADD COLUMN mode_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN mode_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN mode_title TEXT NOT NULL DEFAULT '';
ALTER TABLE schedules ADD COLUMN mode_id INTEGER NOT NULL DEFAULT 0;`,
	// Worktrees: a linked worktree in use is a project of its own under the
	// project it belongs to, which gives it its own tasks, queue and folder. A
	// moved task remembers the folder its provider last ran in until its next
	// turn. See specs/104-worktrees.md.
	`ALTER TABLE projects ADD COLUMN parent_project_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE projects ADD COLUMN worktree_setup TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_projects_parent ON projects(parent_project_id);
ALTER TABLE sessions ADD COLUMN moved_from TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN worktree_offer TEXT NOT NULL DEFAULT '';`,
}

// migrate reports whether it created the schema in an empty database.
func migrate(db *sql.DB, path string) (bool, error) {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return false, fmt.Errorf("read schema version: %w", err)
	}
	if version < 0 || version > len(migrations) {
		return false, fmt.Errorf("database schema version %d is unsupported (this executable supports 0–%d); use a newer Agenttik version or restore a compatible backup", version, len(migrations))
	}
	if version == len(migrations) {
		return false, nil
	}
	backup := ""
	if version > 0 {
		var err error
		backup, err = backupBeforeMigration(db, path, version)
		if err != nil {
			return false, fmt.Errorf("back up database before migration: %w", err)
		}
	}
	if err := applyMigrations(db, version, migrations); err != nil {
		if backup != "" {
			return false, fmt.Errorf("%w (pre-upgrade backup: %s)", err, backup)
		}
		return false, err
	}
	return version == 0, nil
}

// Each step commits its SQL and version together, so a restart resumes at the
// first unfinished step. Keep the list explicit so failure/retry can be tested.
func applyMigrations(db *sql.DB, version int, steps []string) error {
	for i := version; i < len(steps); i++ {
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(steps[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		// PRAGMA does not accept placeholders.
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: set version: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migration %d: commit: %w", i+1, err)
		}
	}
	return nil
}

// VACUUM INTO includes committed WAL data; copying the database file does not.
// Publish only a fully written, synced snapshot. Keep previous backups intact.
func backupBeforeMigration(db *sql.DB, path string, version int) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), fmt.Sprintf("%s.before-v%d-to-v%d-*.pending", filepath.Base(path), version, len(migrations)))
	if err != nil {
		return "", err
	}
	pending := f.Name()
	defer os.Remove(pending)
	if err := f.Close(); err != nil {
		return "", err
	}
	if _, err := db.Exec("VACUUM INTO ?", pending); err != nil {
		return "", err
	}
	f, err = os.OpenFile(pending, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return "", syncErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	backup := strings.TrimSuffix(pending, ".pending") + ".db"
	if err := os.Rename(pending, backup); err != nil {
		return "", err
	}
	return backup, nil
}
