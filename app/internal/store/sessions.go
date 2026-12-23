package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// firstPromptCol is the prompt a session opened with, which the sidebar shows
// on hover. It is capped in SQL: the tooltip clamps to five lines, and 600
// characters is already more than five of them hold at its width, so the rest
// would only weigh down every list. A session that has not run yet has no
// message of its own, so the prompt still waiting in its queue stands in.
const firstPromptCol = `COALESCE(
	(SELECT substr(m.content, 1, 600) FROM messages m
	  WHERE m.session_id = s.id AND m.role = '` + RoleUser + `' ORDER BY m.id LIMIT 1),
	(SELECT substr(q.prompt, 1, 600) FROM queued_messages q
	  WHERE q.session_id = s.id ORDER BY q.id LIMIT 1), '')`

const sessionCols = `s.id, s.project_id, s.title, s.provider, s.account_id, s.provider_session_id,
	s.model, s.effort, s.permission, s.source, s.status,
	s.created_at, s.updated_at, s.last_active_at, s.done_at, s.position, s.flag,
	(SELECT COUNT(*) FROM queued_messages q WHERE q.session_id = s.id),
	s.schedule_id, s.project_prompt, s.mode_id, s.mode_title, s.summary,
	s.parent_id, s.anchor_message_id, s.anchor_quote, s.origin_id,
	s.moved_from, s.worktree_offer, p.name, p.path, p.kind, ` + firstPromptCol

func scanSession(sc interface{ Scan(...any) error }) (*Session, error) {
	var v Session
	err := sc.Scan(&v.ID, &v.ProjectID, &v.Title, &v.Provider, &v.AccountID, &v.ProviderSessionID,
		&v.Model, &v.Effort, &v.Permission, &v.Source, &v.Status,
		&v.CreatedAt, &v.UpdatedAt, &v.LastActiveAt, &v.DoneAt, &v.Position, &v.Flag,
		&v.QueueCount, &v.ScheduleID, &v.ProjectPrompt, &v.ModeID, &v.ModeTitle, &v.Summary,
		&v.ParentID, &v.AnchorMessageID, &v.AnchorQuote, &v.OriginID,
		&v.MovedFrom, &v.WorktreeOffer,
		&v.ProjectName, &v.ProjectPath, &v.ProjectKind, &v.Prompt)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) CreateSession(v *Session) error {
	now := nowMillis()
	v.CreatedAt, v.UpdatedAt, v.LastActiveAt = now, now, now
	if v.Source == "" {
		v.Source = "agenttik"
	}
	if v.Status == "" {
		v.Status = StatusIdle
	}
	_, err := s.db.Exec(
		`INSERT INTO sessions (id, project_id, title, provider, account_id, provider_session_id,
		    model, effort, permission, source, status, created_at, updated_at, last_active_at,
		    schedule_id, parent_id, anchor_message_id, anchor_quote, origin_id, mode_id, position)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,
		    (SELECT CASE (SELECT new_item_position FROM general_config WHERE id = 1)
		      WHEN 'bottom' THEN COALESCE(MAX(position), 0) + 1
		      ELSE COALESCE(MIN(position), 0) - 1 END FROM sessions WHERE project_id = ?))`,
		v.ID, v.ProjectID, v.Title, v.Provider, v.AccountID, v.ProviderSessionID,
		v.Model, v.Effort, v.Permission, v.Source, v.Status,
		v.CreatedAt, v.UpdatedAt, v.LastActiveAt, v.ScheduleID,
		v.ParentID, v.AnchorMessageID, v.AnchorQuote, v.OriginID, v.ModeID, v.ProjectID)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (s *Store) GetSession(id string) (*Session, error) {
	row := s.db.QueryRow(
		`SELECT `+sessionCols+` FROM sessions s JOIN projects p ON p.id = s.project_id
		 WHERE s.id = ?`, id)
	v, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get session %s: %w", id, err)
	}
	return v, nil
}

// SessionFilter drives the Sessions sidebar and the project view.
type SessionFilter struct {
	Since       int64 // unix millis; 0 means no lower bound
	ProjectID   int64 // 0 means all projects
	Query       string
	Limit       int
	Offset      int
	Newest      bool   // newest created session, for new-task model defaults
	ExcludeDone bool   // the project views hide ticked-off sessions
	OnlyDone    bool   // ... and list them separately, under their own filter
	Flag        string // only sessions with this mark; "" means any or none
}

// ListSessions orders one project's sessions by the order they were dragged
// into, and every other listing by running first, then recency. An
// archived-only listing is history rather than a list anyone arranged, so it
// comes back newest first, whether or not it is scoped to a project.
func (s *Store) ListSessions(f SessionFilter) ([]Session, error) {
	// Threads are drawn under their message, never in a list of tasks.
	where := []string{"s.parent_id = ''"}
	var args []any
	// Running sessions always show, however old their last activity is.
	if f.Since > 0 {
		where = append(where, "(s.last_active_at >= ? OR s.status = ?)")
		args = append(args, f.Since, StatusRunning)
	}
	if f.ProjectID > 0 {
		if f.OnlyDone {
			// A worktree has no page of its own to list what it finished.
			where = append(where, "s.project_id IN (SELECT id FROM projects WHERE id = ? OR parent_project_id = ?)")
			args = append(args, f.ProjectID, f.ProjectID)
		} else if f.Newest {
			// A new worktree starts tasks the way its project last did.
			where = append(where, `s.project_id IN (SELECT id FROM projects WHERE
				CASE parent_project_id WHEN 0 THEN id ELSE parent_project_id END =
				(SELECT CASE parent_project_id WHEN 0 THEN id ELSE parent_project_id END FROM projects WHERE id = ?))`)
			args = append(args, f.ProjectID)
		} else {
			where = append(where, "s.project_id = ?")
			args = append(args, f.ProjectID)
		}
	}
	if f.ExcludeDone {
		where = append(where, "s.done_at = 0")
	}
	if f.OnlyDone {
		where = append(where, "s.done_at > 0")
	}
	if f.Flag != "" {
		where = append(where, "s.flag = ?")
		args = append(args, f.Flag)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, "(s.title LIKE ? OR p.name LIKE ? OR p.path LIKE ?)")
		like := "%" + q + "%"
		args = append(args, like, like, like)
	}
	sqlStr := `SELECT ` + sessionCols + ` FROM sessions s JOIN projects p ON p.id = s.project_id
		WHERE ` + strings.Join(where, " AND ")
	if f.Newest {
		sqlStr += ` ORDER BY s.created_at DESC, s.id DESC`
	} else if f.OnlyDone {
		sqlStr += ` ORDER BY s.last_active_at DESC, s.id DESC`
	} else if f.ProjectID > 0 {
		sqlStr += ` ORDER BY s.position, s.last_active_at DESC`
	} else {
		sqlStr += ` ORDER BY (s.status = '` + StatusRunning + `') DESC, s.last_active_at DESC`
	}
	if f.Limit > 0 {
		sqlStr += " LIMIT ?"
		args = append(args, f.Limit)
		if f.Offset > 0 {
			sqlStr += " OFFSET ?"
			args = append(args, f.Offset)
		}
	}

	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	out := []Session{}
	for rows.Next() {
		v, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("list sessions: %w", err)
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

func (s *Store) SetSessionStatus(id, status string) error {
	now := nowMillis()
	_, err := s.db.Exec(
		`UPDATE sessions SET status = ?, updated_at = ?, last_active_at = ? WHERE id = ?`,
		status, now, now, id)
	if err != nil {
		return fmt.Errorf("set session status: %w", err)
	}
	return nil
}

func (s *Store) SetProviderSessionID(id, providerSessionID string) error {
	_, err := s.db.Exec(
		`UPDATE sessions SET provider_session_id = ?, updated_at = ? WHERE id = ?`,
		providerSessionID, nowMillis(), id)
	if err != nil {
		return fmt.Errorf("set provider session id: %w", err)
	}
	return nil
}

func (s *Store) SetSessionTitle(id, title string) error {
	_, err := s.db.Exec(`UPDATE sessions SET title = ?, updated_at = ? WHERE id = ?`,
		title, nowMillis(), id)
	if err != nil {
		return fmt.Errorf("set session title: %w", err)
	}
	return nil
}

// SetSessionFlag marks a session with a star, a warning or a danger sign, or
// clears the mark. Like archiving, it is not activity.
func (s *Store) SetSessionFlag(id, flag string) error {
	if !ValidFlag(flag) {
		return fmt.Errorf("unknown flag %q", flag)
	}
	res, err := s.db.Exec(`UPDATE sessions SET flag = ?, updated_at = ? WHERE id = ?`,
		flag, nowMillis(), id)
	if err != nil {
		return fmt.Errorf("set session flag: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RetitleSession replaces a title only if the row still holds the one the
// caller last wrote, and reports whether it did. A generated title arrives
// seconds after the placeholder it replaces, and by then the user may have
// named the task themselves; their name wins.
func (s *Store) RetitleSession(id, title, expect string) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE sessions SET title = ?, updated_at = ? WHERE id = ? AND title = ?`,
		title, nowMillis(), id, expect)
	if err != nil {
		return false, fmt.Errorf("retitle session: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("retitle session: %w", err)
	}
	return n > 0, nil
}

// SetSessionModel records a mid-session model choice. Changing provider also
// clears its opaque thread id: a Codex thread cannot be resumed by Claude,
// and vice versa.
// SetSessionProjectPrompt records the project prompt a conversation was opened
// with, which is prepended to the first prompt its provider is given, and the
// title of the mode it began with, if any. Written once, when the conversation
// accepts its first prompt: from then on it is what this conversation was
// told, not what the project or the mode currently says.
func (s *Store) SetSessionProjectPrompt(id, prompt, modeTitle string) error {
	_, err := s.db.Exec(
		`UPDATE sessions SET project_prompt = ?, mode_title = ? WHERE id = ?`, prompt, modeTitle, id)
	if err != nil {
		return fmt.Errorf("set project prompt on session %s: %w", id, err)
	}
	return nil
}

func (s *Store) SetSessionModel(id, provider string, accountID int64, model, effort string, resetProviderSession bool) error {
	query := `UPDATE sessions SET provider = ?, account_id = ?, model = ?, effort = ?, updated_at = ? WHERE id = ?`
	args := []any{provider, accountID, model, effort, nowMillis(), id}
	if resetProviderSession {
		query = `UPDATE sessions SET provider = ?, account_id = ?, provider_session_id = '', model = ?, effort = ?, updated_at = ? WHERE id = ?`
	}
	_, err := s.db.Exec(query, args...)
	if err != nil {
		return fmt.Errorf("set session model: %w", err)
	}
	return nil
}

// SetSessionPermission applies to the next turn. CLI conversations restart so
// their sandbox is recreated; direct API turns rebuild tools on every request.
func (s *Store) SetSessionPermission(id, permission string, resetProviderSession bool) error {
	query := `UPDATE sessions SET permission = ?, updated_at = ? WHERE id = ?`
	if resetProviderSession {
		query = `UPDATE sessions SET permission = ?, provider_session_id = '', updated_at = ? WHERE id = ?`
	}
	result, err := s.db.Exec(query, permission, nowMillis(), id)
	if err != nil {
		return fmt.Errorf("set session permission: %w", err)
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSessionDone ticks a session off, or unticks it. Doing so is not activity,
// so last_active_at is left alone and the Sessions window keeps showing it.
func (s *Store) SetSessionDone(id string, done bool) error {
	var at int64
	if done {
		at = nowMillis()
	}
	res, err := s.db.Exec(`UPDATE sessions SET done_at = ?, updated_at = ? WHERE id = ?`,
		at, nowMillis(), id)
	if err != nil {
		return fmt.Errorf("set session done: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSessionSummary records what a finished task turned out to be. Writing it
// is not activity either: a summary is written as the task is archived, and
// archiving deliberately leaves last_active_at alone.
func (s *Store) SetSessionSummary(id, summary string) error {
	_, err := s.db.Exec(`UPDATE sessions SET summary = ? WHERE id = ?`, summary, id)
	if err != nil {
		return fmt.Errorf("set session summary: %w", err)
	}
	return nil
}

// ReorderSessions numbers the given sessions 1..n in the order supplied. Ids
// belonging to another project are ignored rather than moved.
func (s *Store) ReorderSessions(projectID int64, ids []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("reorder sessions: %w", err)
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`UPDATE sessions SET position = ? WHERE id = ? AND project_id = ?`)
	if err != nil {
		return fmt.Errorf("reorder sessions: %w", err)
	}
	defer stmt.Close()
	for i, id := range ids {
		if _, err := stmt.Exec(i+1, id, projectID); err != nil {
			return fmt.Errorf("reorder sessions: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("reorder sessions: %w", err)
	}
	return nil
}

// queuedCols is one column list for every read of the queue, so a row scans
// the same way wherever it is read from.
const queuedCols = `id, session_id, prompt, provider, account_id, model, effort, created_at,
	retry_at, retry_count, retry_error`

// queuedOrder is the order a session's queue runs in: when each prompt was
// accepted, id breaking a tie inside one millisecond. A retried prompt wins
// that tie so later prompts cannot pass it when it is reinserted with a new id.
// Acceptance time rather than id keeps a requeued prompt in its original
// place. See RequeueMessage.
const queuedOrder = ` ORDER BY created_at, (retry_count > 0) DESC, id`

func scanQueued(row interface{ Scan(...any) error }) (*QueuedMessage, error) {
	v := &QueuedMessage{}
	err := row.Scan(&v.ID, &v.SessionID, &v.Prompt, &v.Provider, &v.AccountID, &v.Model, &v.Effort,
		&v.CreatedAt, &v.RetryAt, &v.RetryCount, &v.RetryError)
	return v, err
}

// EnqueueMessage persists a prompt and its chosen provider settings until the
// project runner selects it. Queue order inside one session is first in, first
// out.
func (s *Store) EnqueueMessage(sessionID, prompt, provider string, accountID int64, model, effort string) (*QueuedMessage, error) {
	v := &QueuedMessage{SessionID: sessionID, Prompt: prompt, Provider: provider, AccountID: accountID, Model: model, Effort: effort, CreatedAt: nowMillis()}
	res, err := s.db.Exec(`INSERT INTO queued_messages (session_id, prompt, provider, account_id, model, effort, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, v.SessionID, v.Prompt, v.Provider, v.AccountID, v.Model, v.Effort, v.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("enqueue message: %w", err)
	}
	v.ID, _ = res.LastInsertId()
	return v, nil
}

// RequeueMessage puts a prompt back after its turn failed on a provider that
// was away, held until retryAt and carrying the failure that put it there.
//
// It keeps the acceptance time the prompt already had, which is what returns
// it to the place in the queue it left rather than behind whatever was queued
// while it ran. The waiting timer in the transcript keeps counting from the
// same moment for the same reason: the wait the user is being told about
// started when they sent it. See 045-provider-outage-retry.md.
func (s *Store) RequeueMessage(v QueuedMessage, retryAt int64, failure string) (*QueuedMessage, error) {
	return s.RequeueTaken(v, retryAt, failure, 0)
}

// RequeueTaken is RequeueMessage for a prompt stored in the transcript as
// message taken, a follow-up the running turn had started on: the message
// leaves the transcript in the same transaction, so the prompt is never in
// both. 0 takes nothing out.
func (s *Store) RequeueTaken(v QueuedMessage, retryAt int64, failure string, taken int64) (*QueuedMessage, error) {
	v.RetryAt, v.RetryCount, v.RetryError = retryAt, v.RetryCount+1, failure
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("requeue message: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO queued_messages
		(session_id, prompt, provider, account_id, model, effort, created_at, retry_at, retry_count, retry_error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.SessionID, v.Prompt, v.Provider, v.AccountID, v.Model, v.Effort, v.CreatedAt,
		v.RetryAt, v.RetryCount, v.RetryError)
	if err != nil {
		return nil, fmt.Errorf("requeue message: %w", err)
	}
	v.ID, _ = res.LastInsertId()
	if taken != 0 {
		if _, err := tx.Exec(`DELETE FROM messages WHERE id = ?`, taken); err != nil {
			return nil, fmt.Errorf("requeue message: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("requeue message: %w", err)
	}
	return &v, nil
}

// ResumePrompt is what agenttik sends on the user's behalf to pick up work a
// provider outage cut short. See 045-provider-outage-retry.md.
const ResumePrompt = "go on"

// DropResumes removes a session's waiting ResumePrompt, if it has one, unless
// it is row except. It is moot once the conversation has moved on without it.
func (s *Store) DropResumes(sessionID string, except int64) error {
	_, err := s.db.Exec(`DELETE FROM queued_messages
		WHERE session_id = ? AND retry_count > 0 AND prompt = ? AND id <> ?`, sessionID, ResumePrompt, except)
	if err != nil {
		return fmt.Errorf("drop resumes: %w", err)
	}
	return nil
}

// NextQueuedMessage returns the oldest prompt only when it is ready to run.
// A retry holds later prompts in the same task until its wait is over.
func (s *Store) NextQueuedMessage(sessionID string, now int64) (*QueuedMessage, error) {
	v, err := scanQueued(s.db.QueryRow(`SELECT `+queuedCols+` FROM queued_messages
		WHERE session_id = ?`+queuedOrder+` LIMIT 1`, sessionID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("next queued message: %w", err)
	}
	if v.RetryAt > now {
		return nil, nil
	}
	return v, nil
}

// GetQueuedMessage returns one waiting prompt. Its session id lets callers
// verify that a queue item belongs to the session they are acting on.
func (s *Store) GetQueuedMessage(id int64) (*QueuedMessage, error) {
	v, err := scanQueued(s.db.QueryRow(`SELECT `+queuedCols+` FROM queued_messages WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get queued message %d: %w", id, err)
	}
	return v, nil
}

// ListQueuedMessages returns everything still waiting in one session, oldest
// first, which is the order the scheduler will run them in. Always a slice, so
// the transcript can iterate it without a guard.
func (s *Store) ListQueuedMessages(sessionID string) ([]QueuedMessage, error) {
	rows, err := s.db.Query(`SELECT `+queuedCols+` FROM queued_messages
		WHERE session_id = ?`+queuedOrder, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list queued messages: %w", err)
	}
	defer rows.Close()

	out := []QueuedMessage{}
	for rows.Next() {
		v, err := scanQueued(rows)
		if err != nil {
			return nil, fmt.Errorf("list queued messages: %w", err)
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// RetryProjects names the projects holding a prompt whose wait is over, so the
// clock that retries them scans one indexed table instead of every session.
// A prompt only waiting its turn has retry_at 0 and is not one of these: the
// scheduler already reaches it when the project falls idle.
func (s *Store) RetryProjects(now int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT DISTINCT s.project_id
		FROM queued_messages q JOIN sessions s ON s.id = q.session_id
		WHERE q.retry_at > 0 AND q.retry_at <= ?`, now)
	if err != nil {
		return nil, fmt.Errorf("retry projects: %w", err)
	}
	defer rows.Close()

	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("retry projects: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetQueuedMessage changes one waiting prompt's text and model choice without
// altering the session default. The runner applies the choice when it claims
// the prompt.
func (s *Store) SetQueuedMessage(id int64, prompt, provider string, accountID int64, model, effort string) error {
	res, err := s.db.Exec(`UPDATE queued_messages SET prompt = ?, provider = ?, account_id = ?, model = ?, effort = ? WHERE id = ?`,
		prompt, provider, accountID, model, effort, id)
	if err != nil {
		return fmt.Errorf("set queued message: %w", err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set queued message: %w", err)
	}
	if changed == 0 {
		return ErrNotFound
	}
	return nil
}

// RemoveQueuedMessage drops a prompt after its turn claims it or the user deletes it.
func (s *Store) RemoveQueuedMessage(id int64) error {
	_, err := s.db.Exec(`DELETE FROM queued_messages WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("remove queued message: %w", err)
	}
	return nil
}

// StopQueuedMessages moves waiting prompts into the transcript atomically, so
// stopping scheduling never discards accepted text. No turn has run for these
// messages, so they have no turn id. A waiting ResumePrompt is dropped: the
// user never wrote it.
func (s *Store) StopQueuedMessages(sessionID string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("stop queued messages: %w", err)
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO messages (session_id, role, content, created_at)
		SELECT session_id, ?, prompt, created_at FROM queued_messages
		WHERE session_id = ? AND NOT (retry_count > 0 AND prompt = ?)`+queuedOrder, RoleUser, sessionID, ResumePrompt)
	if err != nil {
		return 0, fmt.Errorf("preserve queued messages: %w", err)
	}
	res, err := tx.Exec(`DELETE FROM queued_messages WHERE session_id = ?`, sessionID)
	if err != nil {
		return 0, fmt.Errorf("stop queued messages: %w", err)
	}
	removed, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("stop queued messages: %w", err)
	}
	return removed, nil
}

func (s *Store) QueueCount(sessionID string) (int64, error) {
	var count int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM queued_messages WHERE session_id = ?`, sessionID).Scan(&count); err != nil {
		return 0, fmt.Errorf("queue count: %w", err)
	}
	return count, nil
}

// NextQueuedRun picks the session whose queue runs next in a project, and the
// prompt it will run. It follows the projects visible session order, and a
// preferred session is returned first while it still has work, so a sessions
// own queue drains before the scheduler returns to the projects top-to-bottom
// scan.
//
// A provider retry keeps priority over every other queued task, including
// while its deadline is in the future. Reading that priority from the queue
// preserves it across restarts and completions of explicitly parallel turns.
func (s *Store) NextQueuedRun(projectID int64, preferredSessionID string, now int64) (*Session, *QueuedMessage, error) {
	ready := func(sess *Session) (*Session, *QueuedMessage, error) {
		if sess.QueueCount == 0 {
			return nil, nil, nil
		}
		queued, err := s.NextQueuedMessage(sess.ID, now)
		if err != nil || queued == nil {
			return nil, nil, err
		}
		return sess, queued, nil
	}

	var retrySessionID string
	err := s.db.QueryRow(`SELECT q.session_id FROM queued_messages q
		JOIN sessions s ON s.id = q.session_id
		WHERE s.project_id = ? AND s.done_at = 0 AND q.retry_count > 0
		ORDER BY q.created_at, q.id LIMIT 1`, projectID).Scan(&retrySessionID)
	if err == nil {
		sess, err := s.GetSession(retrySessionID)
		if err != nil {
			return nil, nil, err
		}
		return ready(sess)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fmt.Errorf("next queued retry: %w", err)
	}

	if preferredSessionID != "" {
		sess, err := s.GetSession(preferredSessionID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, nil, err
		}
		if sess != nil && sess.ProjectID == projectID {
			if sess, queued, err := ready(sess); err != nil || queued != nil {
				return sess, queued, err
			}
		}
	}
	rows, err := s.ListSessions(SessionFilter{ProjectID: projectID, ExcludeDone: true})
	if err != nil {
		return nil, nil, err
	}
	for i := range rows {
		if rows[i].ID == preferredSessionID {
			continue
		}
		if sess, queued, err := ready(&rows[i]); err != nil || queued != nil {
			return sess, queued, err
		}
	}
	return nil, nil, nil
}

// DeleteSession deletes a session and the threads opened from it.
func (s *Store) DeleteSession(id string) error {
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE parent_id = ?`, id); err != nil {
		return fmt.Errorf("delete threads of %s: %w", id, err)
	}
	res, err := s.db.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete session %s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ResetRunningSessions clears the running flag left behind by a crash, since
// no turn survives a restart. A session holding a retry waits for it.
func (s *Store) ResetRunningSessions() error {
	_, err := s.db.Exec(`UPDATE sessions SET status = CASE WHEN EXISTS (
		SELECT 1 FROM queued_messages q WHERE q.session_id = sessions.id AND q.retry_count > 0)
		THEN ? ELSE ? END WHERE status = ?`, StatusWaiting, StatusIdle, StatusRunning)
	if err != nil {
		return fmt.Errorf("reset running sessions: %w", err)
	}
	_, err = s.db.Exec(
		`UPDATE turns SET status = 'interrupted', ended_at = ? WHERE status = 'running'`,
		nowMillis())
	if err != nil {
		return fmt.Errorf("reset running turns: %w", err)
	}
	_, err = s.db.Exec(
		`UPDATE messages SET content = json_set(content, '$.status', 'stopped',
		 '$.ended_at', ?, '$.summary', 'turn interrupted')
		 WHERE session_id IN (SELECT session_id FROM turns WHERE status = 'interrupted')
		 AND role = ? AND json_extract(content, '$.status') = 'running'
		 AND turn_id IN (SELECT id FROM turns WHERE status = 'interrupted')`,
		nowMillis(), RoleBackground)
	if err != nil {
		return fmt.Errorf("reset background tasks: %w", err)
	}
	return nil
}

// ThreadRef is a thread as its conversation draws it: a chip under the
// message it quotes, until it is opened. Replies counts the agent's answers.
type ThreadRef struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Status          string `json:"status"`
	AnchorMessageID int64  `json:"anchor_message_id"`
	AnchorQuote     string `json:"anchor_quote"`
	CreatedAt       int64  `json:"created_at"`
	LastActiveAt    int64  `json:"last_active_at"`
	Replies         int64  `json:"replies"`
}

// ListThreads lists the threads opened from a session, oldest first.
func (s *Store) ListThreads(parentID string) ([]ThreadRef, error) {
	rows, err := s.db.Query(
		`SELECT s.id, s.title, s.status, s.anchor_message_id, s.anchor_quote,
		        s.created_at, s.last_active_at,
		        (SELECT COUNT(*) FROM messages m WHERE m.session_id = s.id AND m.role = ?)
		   FROM sessions s WHERE s.parent_id = ? ORDER BY s.created_at, s.id`,
		RoleAssistant, parentID)
	if err != nil {
		return nil, fmt.Errorf("threads of %s: %w", parentID, err)
	}
	defer rows.Close()
	out := []ThreadRef{}
	for rows.Next() {
		var t ThreadRef
		if err := rows.Scan(&t.ID, &t.Title, &t.Status, &t.AnchorMessageID, &t.AnchorQuote,
			&t.CreatedAt, &t.LastActiveAt, &t.Replies); err != nil {
			return nil, fmt.Errorf("threads of %s: %w", parentID, err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ThreadsFrom names the threads quoting a message at or after from: the ones
// an edit that truncates the transcript there takes with it.
func (s *Store) ThreadsFrom(parentID string, from int64) ([]string, error) {
	rows, err := s.db.Query(
		`SELECT id FROM sessions WHERE parent_id = ? AND anchor_message_id >= ?`, parentID, from)
	if err != nil {
		return nil, fmt.Errorf("threads of %s from %d: %w", parentID, from, err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CopyMessages copies a session's transcript into another, without turns: a
// task spawned from a thread shows the thread it continues, and its cost
// stays with the thread that spent it.
func (s *Store) CopyMessages(from, to string) error {
	_, err := s.db.Exec(
		`INSERT INTO messages (session_id, turn_id, role, content, created_at)
		 SELECT ?, NULL, role, content, created_at FROM messages
		  WHERE session_id = ? AND role IN (?, ?, ?, ?) ORDER BY id`,
		to, from, RoleUser, RoleAssistant, RoleTool, RoleError)
	if err != nil {
		return fmt.Errorf("copy messages %s to %s: %w", from, to, err)
	}
	return nil
}
