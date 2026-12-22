package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrateIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	for i := 0; i < 2; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		s.Close()
	}
}

func TestProjectWithOpenSessions(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject("agenttik", "/home/u/agenttik")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	// The sidebar keeps every open session so each can be reordered there.
	for i := 0; i < 6; i++ {
		sess := &Session{ID: string(rune('a' + i)), ProjectID: p.ID,
			Title: "session", Provider: "claude", Model: "opus"}
		if err := s.CreateSession(sess); err != nil {
			t.Fatalf("create session %d: %v", i, err)
		}
	}
	projects, err := s.ListProjects()
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}
	if len(projects) != 1 {
		t.Fatalf("got %d projects, want 1", len(projects))
	}
	if got := len(projects[0].RecentSessions); got != 6 {
		t.Errorf("got %d open sessions, want 6", got)
	}
}

// The sidebar tells how long a task was left alone from this field, so what is
// not a run, such as a mark, must not move it.
func TestProjectSessionsReportLastActive(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject("project", "/tmp/project")
	must(t, err)
	must(t, s.CreateSession(&Session{ID: "task", ProjectID: p.ID, Provider: "fake", Model: "fake"}))
	const old = int64(1_700_000_000_000)
	_, err = s.db.Exec(`UPDATE sessions SET last_active_at = ? WHERE id = 'task'`, old)
	must(t, err)
	must(t, s.SetSessionTitle("task", "renamed"))
	lastActive := func() int64 {
		t.Helper()
		projects, err := s.ListProjects()
		must(t, err)
		return projects[0].RecentSessions[0].LastActiveAt
	}
	if got := lastActive(); got != old {
		t.Fatalf("last active = %d, want %d", got, old)
	}
	must(t, s.SetSessionStatus("task", StatusRunning))
	if got := lastActive(); got <= old {
		t.Fatalf("last active after a run = %d, want later than %d", got, old)
	}
}

func TestProjectSessionsReportLatestCompletedTurn(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject("project", "/tmp/project")
	must(t, err)
	must(t, s.CreateSession(&Session{ID: "task", ProjectID: p.ID, Provider: "fake", Model: "fake"}))
	check := func(want int64) {
		t.Helper()
		projects, err := s.ListProjects()
		must(t, err)
		if got := projects[0].RecentSessions[0].LastCompletedTurnID; got != want {
			t.Fatalf("latest completed turn = %d, want %d", got, want)
		}
	}
	check(0)
	first, err := s.StartTurn("task", "fake", "")
	must(t, err)
	check(0)
	first.Status = "done"
	must(t, s.FinishTurn(first))
	check(first.ID)
	second, err := s.StartTurn("task", "fake", "")
	must(t, err)
	check(first.ID)
	second.Status = "error"
	must(t, s.FinishTurn(second))
	check(second.ID)
	third, err := s.StartTurn("task", "fake", "")
	must(t, err)
	must(t, s.DiscardTurn(third.ID))
	check(second.ID)
}

func TestReorderProjectsDrivesSidebarOrder(t *testing.T) {
	s := testStore(t)
	a, _ := s.CreateProject("alpha", "/tmp/alpha")
	b, _ := s.CreateProject("beta", "/tmp/beta")
	c, _ := s.CreateProject("charlie", "/tmp/charlie")

	must(t, s.ReorderProjects([]int64{c.ID, a.ID, b.ID}))
	projects, err := s.ListProjects()
	must(t, err)
	if got := []int64{projects[0].ID, projects[1].ID, projects[2].ID}; got[0] != c.ID || got[1] != a.ID || got[2] != b.ID {
		t.Errorf("project order = %v, want [%d %d %d]", got, c.ID, a.ID, b.ID)
	}
}

func TestHiddenProjectRestoresItsVisiblePositionAfterReorder(t *testing.T) {
	s := testStore(t)
	a, _ := s.CreateProject("alpha", "/tmp/alpha")
	b, _ := s.CreateProject("beta", "/tmp/beta")
	c, _ := s.CreateProject("charlie", "/tmp/charlie")
	d, _ := s.CreateProject("delta", "/tmp/delta")

	must(t, s.ReorderProjects([]int64{a.ID, b.ID, c.ID, d.ID}))
	must(t, s.SetProjectHidden(c.ID, true))
	visible, err := s.ListProjects()
	must(t, err)
	if got := projectIDs(visible); !sameIDs(got, []int64{a.ID, b.ID, d.ID}) {
		t.Fatalf("visible after hide = %v, want alpha beta delta", got)
	}
	hidden, err := s.HiddenProjects()
	must(t, err)
	if len(hidden) != 1 || hidden[0].ID != c.ID || hidden[0].Name != "charlie" {
		t.Fatalf("hidden projects = %+v, want charlie only", hidden)
	}

	// Reordering the projects that remain visible must not overwrite the
	// hidden row's saved target position.
	must(t, s.ReorderProjects([]int64{d.ID, a.ID, b.ID}))
	must(t, s.SetProjectHidden(c.ID, false))
	visible, err = s.ListProjects()
	must(t, err)
	if got := projectIDs(visible); !sameIDs(got, []int64{d.ID, a.ID, c.ID, b.ID}) {
		t.Fatalf("visible after restore = %v, want delta alpha charlie beta", got)
	}
	hidden, err = s.HiddenProjects()
	must(t, err)
	if len(hidden) != 0 {
		t.Fatalf("hidden projects after restore = %+v, want empty", hidden)
	}
	got, err := s.GetProject(c.ID)
	must(t, err)
	if got.HiddenAt != 0 || got.HiddenPosition != 0 {
		t.Errorf("restored project hidden state = at %d position %d, want zeroes", got.HiddenAt, got.HiddenPosition)
	}
}

func projectIDs(projects []Project) []int64 {
	ids := make([]int64, len(projects))
	for i, project := range projects {
		ids[i] = project.ID
	}
	return ids
}

func sameIDs(got, want []int64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestListSessionsFilters(t *testing.T) {
	s := testStore(t)
	p1, _ := s.CreateProject("alpha", "/tmp/alpha")
	p2, _ := s.CreateProject("beta", "/tmp/beta")
	must(t, s.CreateSession(&Session{ID: "s1", ProjectID: p1.ID, Title: "fix login", Provider: "claude", Model: "opus"}))
	must(t, s.CreateSession(&Session{ID: "s2", ProjectID: p2.ID, Title: "add tests", Provider: "claude", Model: "opus"}))

	all, err := s.ListSessions(SessionFilter{})
	if err != nil || len(all) != 2 {
		t.Fatalf("all: got %d sessions, err %v", len(all), err)
	}
	if all[0].ProjectName == "" {
		t.Error("project name not joined into session row")
	}

	byProject, _ := s.ListSessions(SessionFilter{ProjectID: p2.ID})
	if len(byProject) != 1 || byProject[0].ID != "s2" {
		t.Errorf("project filter: got %+v", byProject)
	}

	byTitle, _ := s.ListSessions(SessionFilter{Query: "login"})
	if len(byTitle) != 1 || byTitle[0].ID != "s1" {
		t.Errorf("title filter: got %+v", byTitle)
	}

	byPath, _ := s.ListSessions(SessionFilter{Query: "/tmp/beta"})
	if len(byPath) != 1 || byPath[0].ID != "s2" {
		t.Errorf("path filter: got %+v", byPath)
	}
}

func TestRunningSessionsIgnoreWindow(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	must(t, s.CreateSession(&Session{ID: "old", ProjectID: p.ID, Provider: "claude", Model: "opus"}))
	must(t, s.CreateSession(&Session{ID: "run", ProjectID: p.ID, Provider: "claude", Model: "opus", Status: StatusRunning}))

	// A window in the future excludes everything except the running session.
	got, err := s.ListSessions(SessionFilter{Since: nowMillis() + 60_000})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 1 || got[0].ID != "run" {
		t.Errorf("got %+v, want only the running session", got)
	}
}

func TestTurnMetricsAggregate(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	must(t, s.CreateSession(&Session{ID: "s1", ProjectID: p.ID, Provider: "claude", Model: "opus"}))

	for i := 0; i < 2; i++ {
		turn, err := s.StartTurn("s1", "opus", "high")
		if err != nil {
			t.Fatalf("start turn: %v", err)
		}
		turn.InputTokens, turn.OutputTokens, turn.CostUSD = 100, 20, 0.5
		turn.Status = "ok"
		must(t, s.FinishTurn(turn))
	}

	st, err := s.SessionStats("s1")
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if st.Turns != 2 || st.InputTokens != 200 || st.OutputTokens != 40 {
		t.Errorf("got %+v", st)
	}
	if st.CostUSD != 1.0 {
		t.Errorf("cost = %v, want 1.0", st.CostUSD)
	}
}

func TestStarsRoundTrip(t *testing.T) {
	s := testStore(t)
	must(t, s.AddStar("claude", 4, "opus", "high"))
	must(t, s.AddStar("claude", 4, "opus", "high")) // duplicate is a no-op
	stars, _ := s.ListStars()
	if len(stars) != 1 || stars[0].AccountID != 4 {
		t.Fatalf("stars = %+v, want one on account 4", stars)
	}
	must(t, s.AddStar("codex", 0, "sol", "medium"))
	must(t, s.ReorderStars([]Star{stars[0], {Provider: "codex", Model: "sol", Effort: "medium"}}))
	stars, _ = s.ListStars()
	if len(stars) != 2 || stars[0].Provider != "claude" || stars[1].Provider != "codex" {
		t.Fatalf("reordered stars = %+v", stars)
	}
	must(t, s.RemoveStar("claude", 4, "opus", "high"))
	must(t, s.RemoveStar("codex", 0, "sol", "medium"))
	stars, _ = s.ListStars()
	if len(stars) != 0 {
		t.Errorf("got %d stars after remove, want 0", len(stars))
	}

	must(t, s.SetModelChoiceHidden("claude", 4, "opus", true))
	must(t, s.SetModelChoiceHidden("claude", 4, "", true))
	hidden, err := s.ListHiddenModelChoices()
	must(t, err)
	if len(hidden) != 2 || hidden[0].Model != "" || hidden[1].Model != "opus" {
		t.Fatalf("hidden model choices = %+v", hidden)
	}
	must(t, s.SetModelChoiceHidden("claude", 4, "opus", false))
	hidden, err = s.ListHiddenModelChoices()
	must(t, err)
	if len(hidden) != 1 || hidden[0].Model != "" {
		t.Fatalf("hidden model choices after showing opus = %+v", hidden)
	}
}

// TestLastReplyIsTheAgentsClosingProse covers what a finished task is
// summarised from: the newest assistant row, ignoring the user's prompts, the
// tool calls between them and any error the turn ended on.
func TestLastReplyIsTheAgentsClosingProse(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject("alpha", "/tmp/alpha")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	sess := &Session{ID: "s1", ProjectID: p.ID, Provider: "claude", Model: "opus"}
	must(t, s.CreateSession(sess))

	// A task that has not run yet is blank rather than an error: nothing to
	// summarise is the ordinary case, not a failure.
	if reply, err := s.LastReply("s1"); err != nil || reply != "" {
		t.Errorf("LastReply of a session with no messages = %q, %v; want blank", reply, err)
	}

	for _, m := range []struct{ role, content string }{
		{RoleUser, "fix the flaky test"},
		{RoleAssistant, "Looking at the scheduler now."},
		{RoleTool, "Edit app/internal/runner/schedules.go"},
		{RoleAssistant, "Done — the sleep is gone and the test passes."},
		{RoleTool, "Bash go test ./..."},
	} {
		if _, err := s.AddMessage("s1", 0, m.role, m.content); err != nil {
			t.Fatalf("add %s message: %v", m.role, err)
		}
	}
	reply, err := s.LastReply("s1")
	if err != nil {
		t.Fatalf("last reply: %v", err)
	}
	if reply != "Done — the sleep is gone and the test passes." {
		t.Errorf("LastReply = %q", reply)
	}

	// Long replies are capped rather than refused: the question is charged for
	// every time a task is archived.
	long := strings.Repeat("a", 5000)
	if _, err := s.AddMessage("s1", 0, RoleAssistant, long); err != nil {
		t.Fatalf("add long reply: %v", err)
	}
	reply, err = s.LastReply("s1")
	if err != nil {
		t.Fatalf("last reply: %v", err)
	}
	if len(reply) != 4000 {
		t.Errorf("LastReply length = %d, want the 4000-character cap", len(reply))
	}
}

// TestSummaryIsWrittenWithoutTouchingActivity guards the one rule the column
// shares with archiving: a summary is written about a task, not by it, so the
// clock the archive is ordered by must not move.
func TestSummaryIsWrittenWithoutTouchingActivity(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject("alpha", "/tmp/alpha")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	must(t, s.CreateSession(&Session{ID: "s1", ProjectID: p.ID, Provider: "claude", Model: "opus"}))
	before, err := s.GetSession("s1")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}

	must(t, s.SetSessionSummary("s1", "Removed the sleep from the scheduler test"))
	after, err := s.GetSession("s1")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if after.Summary != "Removed the sleep from the scheduler test" {
		t.Errorf("summary = %q", after.Summary)
	}
	if after.LastActiveAt != before.LastActiveAt {
		t.Errorf("last_active_at moved: %d then %d", before.LastActiveAt, after.LastActiveAt)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Project stats span every session in the project, including one still
// running, and ignore other projects.
func TestProjectStatsSpanSessions(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	other, _ := s.CreateProject("beta", "/tmp/beta")
	must(t, s.CreateSession(&Session{ID: "a1", ProjectID: p.ID, Provider: "claude", Model: "opus"}))
	must(t, s.CreateSession(&Session{ID: "a2", ProjectID: p.ID, Provider: "claude", Model: "opus", Status: StatusRunning}))
	must(t, s.CreateSession(&Session{ID: "b1", ProjectID: other.ID, Provider: "claude", Model: "opus"}))

	for _, id := range []string{"a1", "a2", "b1"} {
		turn, err := s.StartTurn(id, "opus", "")
		if err != nil {
			t.Fatalf("start turn: %v", err)
		}
		turn.InputTokens, turn.CostUSD, turn.Status = 10, 0.25, "ok"
		must(t, s.FinishTurn(turn))
	}
	if _, err := s.StartTurn("a2", "opus", ""); err != nil { // still running
		t.Fatalf("start turn: %v", err)
	}

	st, err := s.ProjectStats(p.ID)
	if err != nil {
		t.Fatalf("project stats: %v", err)
	}
	if st.Sessions != 2 || st.Running != 1 {
		t.Errorf("sessions = %d running = %d, want 2 and 1", st.Sessions, st.Running)
	}
	if st.Turns != 3 || st.InputTokens != 20 || st.CostUSD != 0.5 {
		t.Errorf("stats = %+v, want 3 turns, 20 input tokens, cost 0.5", st.Stats)
	}
	if st.LastActiveAt == 0 {
		t.Error("last_active_at not set")
	}

	empty, _ := s.ProjectStats(other.ID + 1)
	if empty.Sessions != 0 || empty.Turns != 0 {
		t.Errorf("unknown project stats = %+v, want zeros", empty)
	}
}

func TestSetProjectName(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	must(t, s.SetProjectName(p.ID, "renamed"))
	got, _ := s.GetProject(p.ID)
	if got.Name != "renamed" {
		t.Errorf("name = %q, want renamed", got.Name)
	}
	if err := s.SetProjectName(p.ID+1, "x"); err != ErrNotFound {
		t.Errorf("rename missing project err = %v, want ErrNotFound", err)
	}
}

func TestDoneSessionsLeaveProjectViewsOnly(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	must(t, s.CreateSession(&Session{ID: "open", ProjectID: p.ID, Provider: "claude", Model: "opus"}))
	must(t, s.CreateSession(&Session{ID: "shut", ProjectID: p.ID, Provider: "claude", Model: "opus"}))
	must(t, s.SetSessionDone("shut", true))

	open, err := s.ListSessions(SessionFilter{ProjectID: p.ID, ExcludeDone: true})
	must(t, err)
	if len(open) != 1 || open[0].ID != "open" {
		t.Errorf("project view = %+v, want only the open session", open)
	}
	all, err := s.ListSessions(SessionFilter{})
	must(t, err)
	if len(all) != 2 {
		t.Errorf("Sessions list = %d rows, want 2: done sessions stay", len(all))
	}
	projects, err := s.ListProjects()
	must(t, err)
	if got := projects[0].RecentSessions; len(got) != 1 || got[0].ID != "open" {
		t.Errorf("sidebar = %+v, want only the open session", got)
	}

	must(t, s.SetSessionDone("shut", false))
	open, err = s.ListSessions(SessionFilter{ProjectID: p.ID, ExcludeDone: true})
	must(t, err)
	if len(open) != 2 {
		t.Errorf("unticking should bring it back, got %d rows", len(open))
	}
}

func TestReorderSessionsDrivesProjectOrder(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	other, _ := s.CreateProject("beta", "/tmp/beta")
	for _, id := range []string{"a", "b", "c"} {
		must(t, s.CreateSession(&Session{ID: id, ProjectID: p.ID, Provider: "claude", Model: "opus"}))
	}
	must(t, s.CreateSession(&Session{ID: "z", ProjectID: other.ID, Provider: "claude", Model: "opus"}))
	zBefore, err := s.GetSession("z")
	must(t, err)

	// "z" belongs to another project and must not be moved into this one.
	must(t, s.ReorderSessions(p.ID, []string{"c", "a", "b", "z"}))
	got, err := s.ListSessions(SessionFilter{ProjectID: p.ID})
	must(t, err)
	if len(got) != 3 || got[0].ID != "c" || got[1].ID != "a" || got[2].ID != "b" {
		t.Fatalf("order = %+v, want c a b", ids(got))
	}
	if z, err := s.GetSession("z"); err != nil || z.Position != zBefore.Position || z.ProjectID != other.ID {
		t.Errorf("session in another project was moved: %+v %v", z, err)
	}

	// A session created after a drag is placed before every existing session.
	must(t, s.CreateSession(&Session{ID: "new", ProjectID: p.ID, Provider: "claude", Model: "opus"}))
	got, err = s.ListSessions(SessionFilter{ProjectID: p.ID})
	must(t, err)
	if got[0].ID != "new" {
		t.Errorf("order = %+v, want the new session first", ids(got))
	}
}

func TestContextTokensComeFromTheLastTurn(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	must(t, s.CreateSession(&Session{ID: "s1", ProjectID: p.ID, Provider: "claude", Model: "opus"}))
	for _, n := range []int64{40_000, 90_000} {
		turn, err := s.StartTurn("s1", "opus", "")
		must(t, err)
		turn.ContextTokens, turn.ContextIsMain, turn.InputTokens, turn.Status = n, true, 10, "ok"
		must(t, s.FinishTurn(turn))
	}
	stats, err := s.SessionStats("s1")
	must(t, err)
	if stats.ContextTokens != 90_000 {
		t.Errorf("context tokens = %d, want the last turn's 90000, not a sum", stats.ContextTokens)
	}
	if stats.InputTokens != 20 {
		t.Errorf("input tokens = %d, want the sum 20", stats.InputTokens)
	}
}

func TestUnverifiedHistoricalContextIsNotShownAsMain(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	must(t, s.CreateSession(&Session{ID: "s1", ProjectID: p.ID, Provider: "codex", Model: "gpt"}))
	turn, err := s.StartTurn("s1", "gpt", "")
	must(t, err)
	turn.ContextTokens, turn.Status = 2_000_000, "ok"
	must(t, s.FinishTurn(turn))

	stats, err := s.SessionStats("s1")
	must(t, err)
	if stats.ContextTokens != 0 {
		t.Errorf("unverified context = %d, want hidden from the main gauge", stats.ContextTokens)
	}
	turns, err := s.ListTurns("s1")
	must(t, err)
	if len(turns) != 1 || turns[0].ContextTokens != 2_000_000 {
		t.Errorf("historical context was not preserved: %+v", turns)
	}
}

func TestStatsPartitionMainAndSubagentUsage(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject("alpha", "/tmp/alpha")
	must(t, s.CreateSession(&Session{ID: "s1", ProjectID: p.ID, Provider: "codex", Model: "gpt"}))

	turn, err := s.StartTurn("s1", "gpt", "")
	must(t, err)
	turn.InputTokens, turn.OutputTokens = 100, 20
	turn.MainInputTokens, turn.MainOutputTokens = 60, 12
	turn.SubagentInputTokens, turn.SubagentOutputTokens = 30, 8
	turn.SubagentCount, turn.UsageBreakdown = 2, true
	turn.Status = "ok"
	must(t, s.FinishTurn(turn))

	// An unscoped turn stays in the task totals without being mislabeled as
	// root usage. The UI derives the remaining 15 tokens as unattributed.
	unscoped, err := s.StartTurn("s1", "gpt", "")
	must(t, err)
	unscoped.InputTokens, unscoped.OutputTokens, unscoped.Status = 15, 1, "ok"
	must(t, s.FinishTurn(unscoped))

	stats, err := s.SessionStats("s1")
	must(t, err)
	if stats.InputTokens != 115 || stats.OutputTokens != 21 ||
		stats.MainInputTokens != 60 || stats.MainOutputTokens != 12 ||
		stats.SubagentInputTokens != 30 || stats.SubagentOutputTokens != 8 ||
		stats.SubagentCount != 2 || stats.UsageBreakdownTurns != 1 {
		t.Errorf("stats = %+v", stats)
	}

	turns, err := s.ListTurns("s1")
	must(t, err)
	if len(turns) != 2 || !turns[0].UsageBreakdown ||
		turns[0].SubagentCount != 2 || turns[1].UsageBreakdown {
		t.Errorf("turns = %+v", turns)
	}
}

func ids(sessions []Session) []string {
	out := make([]string, len(sessions))
	for i, s := range sessions {
		out[i] = s.ID
	}
	return out
}

// TestServerConfigStartsEmpty checks the "never saved" answer the caller
// fills in with the app's own default, and that no lock comes turned on.
func TestServerConfigStartsEmpty(t *testing.T) {
	s := testStore(t)
	got, err := s.GetServerConfig()
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got != (ServerConfig{ScreenEnabled: true}) {
		t.Errorf("GetServerConfig() = %+v, want only screen sharing enabled", got)
	}
}

func TestScreenSharingDefaultsAndPersists(t *testing.T) {
	for name, write := range map[string]func(*Store) error{
		"listener": func(s *Store) error { return s.SetServerConfig(ServerConfig{Port: 7717}) },
		"auth":     func(s *Store) error { return s.SetServerAuth(ServerConfig{AuthEnabled: true}) },
		"tunnel":   func(s *Store) error { return s.SetServerTunnel(true, "credentials") },
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			if err := write(s); err != nil {
				t.Fatal(err)
			}
			if cfg, err := s.GetServerConfig(); err != nil || !cfg.ScreenEnabled {
				t.Fatalf("new config: %+v, %v", cfg, err)
			}
			if err := s.SetScreenEnabled(false); err != nil {
				t.Fatal(err)
			}
			if err := write(s); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(s.Path())
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if cfg, err := reopened.GetServerConfig(); err != nil || cfg.ScreenEnabled {
				t.Fatalf("saved opt-out: %+v, %v", cfg, err)
			}
		})
	}
}

// TestServerConfigAndAuthAreWrittenApart is the property the two writers
// exist for: they share one row, and neither may clear the other's columns.
// Moving the server to a new port must not drop the password, and setting a
// password must not move the server.
func TestServerConfigAndAuthAreWrittenApart(t *testing.T) {
	s := testStore(t)
	if err := s.SetServerConfig(ServerConfig{Enabled: true, Host: "0.0.0.0", Port: 7717}); err != nil {
		t.Fatalf("set config: %v", err)
	}
	auth := ServerConfig{AuthEnabled: true, PasswordHash: "$2a$10$hash", TOTPSecret: "GEZDGNBVGY3TQOJQ"}
	if err := s.SetServerAuth(auth); err != nil {
		t.Fatalf("set auth: %v", err)
	}

	// The lock survives a move.
	if err := s.SetServerConfig(ServerConfig{Enabled: true, Host: "127.0.0.1", Port: 9000}); err != nil {
		t.Fatalf("move: %v", err)
	}
	got, err := s.GetServerConfig()
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Host != "127.0.0.1" || got.Port != 9000 {
		t.Errorf("address = %s:%d, want 127.0.0.1:9000", got.Host, got.Port)
	}
	if !got.AuthEnabled || got.PasswordHash != auth.PasswordHash || got.TOTPSecret != auth.TOTPSecret {
		t.Errorf("the lock was lost moving the server: %+v", got)
	}

	// And the address survives a new password.
	if err := s.SetServerAuth(ServerConfig{AuthEnabled: true, PasswordHash: "$2a$10$other", TOTPSecret: auth.TOTPSecret}); err != nil {
		t.Fatalf("change password: %v", err)
	}
	got, err = s.GetServerConfig()
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.Enabled || got.Host != "127.0.0.1" || got.Port != 9000 {
		t.Errorf("the address was lost changing the password: %+v", got)
	}
	if got.PasswordHash != "$2a$10$other" {
		t.Errorf("PasswordHash = %q, want the new one", got.PasswordHash)
	}
}

// TestServerTunnelIsWrittenApart checks the tunnel's columns and the other
// two writers' leave each other alone.
func TestServerTunnelIsWrittenApart(t *testing.T) {
	s := testStore(t)
	if err := s.SetServerTunnel(true, `{"id":"x"}`); err != nil {
		t.Fatalf("set tunnel: %v", err)
	}
	if err := s.SetServerConfig(ServerConfig{Enabled: true, Host: "127.0.0.1", Port: 9000}); err != nil {
		t.Fatalf("set config: %v", err)
	}
	if err := s.SetServerAuth(ServerConfig{AuthEnabled: true, PasswordHash: "h"}); err != nil {
		t.Fatalf("set auth: %v", err)
	}
	got, err := s.GetServerConfig()
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.TunnelEnabled || got.TunnelCredentials != `{"id":"x"}` {
		t.Errorf("the tunnel was lost: %+v", got)
	}
	if err := s.SetServerTunnel(false, ""); err != nil {
		t.Fatalf("clear tunnel: %v", err)
	}
	got, err = s.GetServerConfig()
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.TunnelEnabled || !got.Enabled || got.Port != 9000 || got.PasswordHash != "h" {
		t.Errorf("after clearing the tunnel: %+v", got)
	}
}

// TestSetServerAuthOnAFreshRow checks the lock can be the first thing ever
// written, which is what happens when somebody turns it on before ever
// touching the host or the port.
func TestSetServerAuthOnAFreshRow(t *testing.T) {
	s := testStore(t)
	if err := s.SetServerAuth(ServerConfig{AuthEnabled: true, PasswordHash: "h", TOTPSecret: "GEZDGNBVGY3TQOJQ"}); err != nil {
		t.Fatalf("set auth: %v", err)
	}
	got, err := s.GetServerConfig()
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.AuthEnabled || got.Host != "" || got.Port != 0 {
		t.Errorf("got %+v, want the lock set and the address still unsaved", got)
	}
}
