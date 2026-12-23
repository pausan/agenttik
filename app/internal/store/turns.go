package store

import (
	"database/sql"
	"errors"
	"fmt"
)

func (s *Store) StartTurn(sessionID, model, effort string) (*Turn, error) {
	t := &Turn{SessionID: sessionID, Model: model, Effort: effort,
		StartedAt: nowMillis(), Status: "running"}
	res, err := s.db.Exec(
		`INSERT INTO turns (session_id, model, effort, started_at, status, provider, account_id, attribution_inferred)
		 VALUES (?, ?, ?, ?, ?, (SELECT provider FROM sessions WHERE id = ?),
		 (SELECT account_id FROM sessions WHERE id = ?), 0)`,
		t.SessionID, t.Model, t.Effort, t.StartedAt, t.Status, sessionID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("start turn: %w", err)
	}
	t.ID, _ = res.LastInsertId()
	return t, nil
}

// HasTurns reports whether the session has ever run a turn. It is what tells
// a conversation's first prompt from the ones after it: a turn row outlives a
// rewritten transcript, so the answer does not change when messages are
// deleted. See 047-project-prompt.md.
func (s *Store) HasTurns(sessionID string) (bool, error) {
	var found int
	err := s.db.QueryRow(
		`SELECT EXISTS(SELECT 1 FROM turns WHERE session_id = ?)`, sessionID).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("turns of session %s: %w", sessionID, err)
	}
	return found == 1, nil
}

// FinishTurn stores reported usage and a separate fallback cost estimate, then closes the turn.
func (s *Store) FinishTurn(t *Turn) error {
	var provider, model string
	if err := s.db.QueryRow("SELECT provider, model FROM turns WHERE id = ?", t.ID).Scan(&provider, &model); err != nil {
		return fmt.Errorf("read turn pricing attribution: %w", err)
	}
	t.EstimatedCostUSD, t.CostEstimateBasis = estimateTurnCost(provider, model, t)
	_, err := s.db.Exec(
		`UPDATE turns SET ended_at = ?, input_tokens = ?, output_tokens = ?,
		    cache_read_tokens = ?, cache_write_tokens = ?, cost_usd = ?,
		    context_tokens = ?, context_is_main = ?, context_window = ?, rate_limits = ?,
		    main_input_tokens = ?, main_output_tokens = ?,
		    main_cache_read_tokens = ?, main_cache_write_tokens = ?,
		    subagent_input_tokens = ?, subagent_output_tokens = ?,
		    subagent_cache_read_tokens = ?, subagent_cache_write_tokens = ?,
		    subagent_count = ?, usage_breakdown = ?,
		    estimated_cost_usd = ?, cost_estimate_basis = ?, status = ?, error = ?
		 WHERE id = ?`,
		nowMillis(), t.InputTokens, t.OutputTokens, t.CacheReadTokens,
		t.CacheWriteTokens, t.CostUSD, t.ContextTokens, t.ContextIsMain, t.ContextWindow,
		t.RateLimits, t.MainInputTokens, t.MainOutputTokens,
		t.MainCacheReadTokens, t.MainCacheWriteTokens,
		t.SubagentInputTokens, t.SubagentOutputTokens,
		t.SubagentCacheReadTokens, t.SubagentCacheWriteTokens,
		t.SubagentCount, t.UsageBreakdown, t.EstimatedCostUSD, t.CostEstimateBasis, t.Status, t.Error, t.ID)
	if err != nil {
		return fmt.Errorf("finish turn %d: %w", t.ID, err)
	}
	return nil
}

// DiscardTurn erases a turn and everything it recorded. It is for an attempt
// that produced nothing: a provider that was away failed before a word of the
// answer arrived, and the prompt is going back in the queue to be tried again.
// Keeping those would grow a prompt bubble and an error bubble per attempt in
// the transcript, and count each one in the turns the session is said to have
// spent, for work that never happened.
//
// Only the caller can know an attempt was empty, so this asks nothing: an
// attempt that got as far as producing text, a tool call, or tokens is kept
// like any other failed turn.
func (s *Store) DiscardTurn(turnID int64) error {
	if _, err := s.db.Exec(`DELETE FROM messages WHERE turn_id = ?`, turnID); err != nil {
		return fmt.Errorf("discard turn %d: %w", turnID, err)
	}
	if _, err := s.db.Exec(`DELETE FROM turns WHERE id = ?`, turnID); err != nil {
		return fmt.Errorf("discard turn %d: %w", turnID, err)
	}
	return nil
}

// statsSelect aggregates a set of turns; the caller appends the WHERE clause.
const statsSelect = `SELECT COUNT(*),
	COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
	COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0),
	SUM(cost_usd), SUM(estimated_cost_usd), SUM(COALESCE(ended_at, started_at) - started_at),
	COALESCE(SUM(main_input_tokens),0), COALESCE(SUM(main_output_tokens),0),
	COALESCE(SUM(main_cache_read_tokens),0), COALESCE(SUM(main_cache_write_tokens),0),
	COALESCE(SUM(subagent_input_tokens),0), COALESCE(SUM(subagent_output_tokens),0),
	COALESCE(SUM(subagent_cache_read_tokens),0), COALESCE(SUM(subagent_cache_write_tokens),0),
	COALESCE(SUM(subagent_count),0), COALESCE(SUM(usage_breakdown),0)
	FROM turns `

func (s *Store) scanStats(where string, args ...any) (*Stats, error) {
	var st Stats
	var cost, estimate sql.NullFloat64
	var dur sql.NullInt64
	err := s.db.QueryRow(statsSelect+where, args...).
		Scan(&st.Turns, &st.InputTokens, &st.OutputTokens,
			&st.CacheReadTokens, &st.CacheWriteTokens, &cost, &estimate, &dur,
			&st.MainInputTokens, &st.MainOutputTokens,
			&st.MainCacheReadTokens, &st.MainCacheWriteTokens,
			&st.SubagentInputTokens, &st.SubagentOutputTokens,
			&st.SubagentCacheReadTokens, &st.SubagentCacheWriteTokens,
			&st.SubagentCount, &st.UsageBreakdownTurns)
	if err != nil {
		return nil, err
	}
	st.CostUSD, st.EstimatedCostUSD, st.DurationMS = cost.Float64, estimate.Float64, dur.Int64
	return &st, nil
}

func (s *Store) SessionStats(sessionID string) (*Stats, error) {
	st, err := s.scanStats(`WHERE session_id = ?`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("session stats %s: %w", sessionID, err)
	}
	// The context in use is the last prompt's size, so this one is read from
	// the newest turn that reported one instead of summed. No rows yet, or a
	// provider that reports none, leaves it at zero and the gauge hides.
	var ctx sql.NullInt64
	err = s.db.QueryRow(
		`SELECT context_tokens FROM turns
		 WHERE session_id = ? AND context_tokens > 0 AND context_is_main = 1
		 ORDER BY id DESC LIMIT 1`,
		sessionID).Scan(&ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session stats %s: %w", sessionID, err)
	}
	st.ContextTokens = ctx.Int64

	// The window is read the same way and from its own row: only a finished
	// turn reports one, so the newest turn with a context size often has none
	// yet. Zero leaves the gauge on the static per-model figure.
	var window sql.NullInt64
	err = s.db.QueryRow(
		`SELECT context_window FROM turns
		 WHERE session_id = ? AND context_window > 0 ORDER BY id DESC LIMIT 1`,
		sessionID).Scan(&window)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session stats %s: %w", sessionID, err)
	}
	st.ContextWindow = window.Int64
	return st, nil
}

// LatestRateLimits is the newest subscription allowance any session of the
// provider recorded on that subscription, with when it was recorded. Empty
// means no turn has ever volunteered one, which is the normal state before
// the first turn of a run.
//
// Scoped to the account as well as the provider: two subscriptions of one
// provider have two allowances, and showing a work account's bars against a
// personal one would be worse than showing none.
func (s *Store) LatestRateLimits(provider string, accountID int64) (string, int64, error) {
	var body string
	var at sql.NullInt64
	err := s.db.QueryRow(
		`SELECT t.rate_limits, COALESCE(t.ended_at, t.started_at)
		 FROM turns t JOIN sessions s ON s.id = t.session_id
		 WHERE s.provider = ? AND s.account_id = ? AND t.rate_limits <> ''
		 ORDER BY t.id DESC LIMIT 1`, provider, accountID).Scan(&body, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("latest rate limits for %s: %w", provider, err)
	}
	return body, at.Int64, nil
}

// ProjectStats aggregates every turn of every session in the project. A
// running turn counts with its elapsed time so far.
func (s *Store) ProjectStats(projectID int64) (*ProjectStats, error) {
	st, err := s.scanStats(
		`WHERE session_id IN (SELECT id FROM sessions WHERE project_id IN (`+projectFamily+`))`, projectID)
	if err != nil {
		return nil, fmt.Errorf("project stats %d: %w", projectID, err)
	}
	ps := &ProjectStats{Stats: *st}
	var last sql.NullInt64
	err = s.db.QueryRow(
		`SELECT COALESCE(SUM(parent_id = ''),0), COALESCE(SUM(status = ?),0), MAX(last_active_at)
		 FROM sessions WHERE project_id IN (SELECT id FROM projects WHERE id = ? OR parent_project_id = ?)`, StatusRunning, projectID, projectID).
		Scan(&ps.Sessions, &ps.Running, &last)
	if err != nil {
		return nil, fmt.Errorf("project stats %d: %w", projectID, err)
	}
	ps.LastActiveAt = last.Int64
	return ps, nil
}

// ProjectDailyMetrics supplies the small activity charts on a project page.
// Sessions and turns are grouped separately, so a quiet day with only one
// kind of activity still has a row. Running turns include time spent so far.
func (s *Store) ProjectDailyMetrics(projectID int64) ([]DailyMetric, error) {
	rows, err := s.db.Query(
		`SELECT day, SUM(sessions), SUM(duration_ms) FROM (
			SELECT strftime('%Y-%m-%d', created_at / 1000, 'unixepoch') AS day,
			       COUNT(*) AS sessions, 0 AS duration_ms
			FROM sessions WHERE project_id IN (`+projectFamily+`) GROUP BY day
			UNION ALL
			SELECT strftime('%Y-%m-%d', t.started_at / 1000, 'unixepoch') AS day,
			       0 AS sessions, SUM(COALESCE(t.ended_at, ?) - t.started_at) AS duration_ms
			FROM turns t JOIN sessions s ON s.id = t.session_id
			WHERE s.project_id IN (`+projectFamily+`) GROUP BY day
		) GROUP BY day ORDER BY day`, projectID, nowMillis())
	if err != nil {
		return nil, fmt.Errorf("project daily metrics %d: %w", projectID, err)
	}
	defer rows.Close()

	out := []DailyMetric{}
	for rows.Next() {
		var metric DailyMetric
		if err := rows.Scan(&metric.Date, &metric.Sessions, &metric.DurationMS); err != nil {
			return nil, fmt.Errorf("project daily metrics %d: %w", projectID, err)
		}
		out = append(out, metric)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("project daily metrics %d: %w", projectID, err)
	}
	return out, nil
}

func (s *Store) ListTurns(sessionID string) ([]Turn, error) {
	rows, err := s.db.Query(
		`SELECT id, session_id, model, effort, started_at, COALESCE(ended_at,0),
		        input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
		        cost_usd, context_tokens, context_is_main, context_window,
		        main_input_tokens, main_output_tokens,
		        main_cache_read_tokens, main_cache_write_tokens,
		        subagent_input_tokens, subagent_output_tokens,
		        subagent_cache_read_tokens, subagent_cache_write_tokens,
		        subagent_count, usage_breakdown,
		        rate_limits, estimated_cost_usd, cost_estimate_basis, status, error
		 FROM turns WHERE session_id = ? ORDER BY id`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list turns: %w", err)
	}
	defer rows.Close()

	out := []Turn{}
	for rows.Next() {
		var t Turn
		if err := rows.Scan(&t.ID, &t.SessionID, &t.Model, &t.Effort, &t.StartedAt,
			&t.EndedAt, &t.InputTokens, &t.OutputTokens, &t.CacheReadTokens,
			&t.CacheWriteTokens, &t.CostUSD, &t.ContextTokens, &t.ContextIsMain, &t.ContextWindow,
			&t.MainInputTokens, &t.MainOutputTokens,
			&t.MainCacheReadTokens, &t.MainCacheWriteTokens,
			&t.SubagentInputTokens, &t.SubagentOutputTokens,
			&t.SubagentCacheReadTokens, &t.SubagentCacheWriteTokens,
			&t.SubagentCount, &t.UsageBreakdown,
			&t.RateLimits, &t.EstimatedCostUSD, &t.CostEstimateBasis, &t.Status, &t.Error); err != nil {
			return nil, fmt.Errorf("list turns: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
