package store

import (
	"errors"
	"testing"
)

// worktreeFixture is a project with one worktree, and a task in each.
func worktreeFixture(t *testing.T, s *Store) (parent, child *Project) {
	t.Helper()
	parent, err := s.CreateProject("repo", "/repo")
	must(t, err)
	must(t, s.SetProjectPrompt(parent.ID, "standing"))
	child, err = s.OpenWorktree(parent.ID, "repo-fix", "/repo-fix")
	must(t, err)
	for id, project := range map[string]int64{"main-task": parent.ID, "fix-task": child.ID} {
		must(t, s.CreateSession(&Session{ID: id, ProjectID: project, Provider: "fake", Model: "m"}))
	}
	return parent, child
}

func TestWorktreesListUnderTheirProject(t *testing.T) {
	s := testStore(t)
	parent, child := worktreeFixture(t, s)
	list, err := s.ListProjects()
	must(t, err)
	if len(list) != 1 || list[0].ID != parent.ID || len(list[0].Worktrees) != 1 {
		t.Fatalf("projects: %+v", list)
	}
	row := list[0].Worktrees[0]
	if row.ID != child.ID || row.ParentProjectID != parent.ID || row.Prompt != "standing" ||
		len(row.RecentSessions) != 1 || row.RecentSessions[0].ID != "fix-task" || row.Schedules == nil {
		t.Fatalf("worktree: %+v", row)
	}
	if again, err := s.OpenWorktree(parent.ID, "x", "/repo-fix"); err != nil || again.ID != child.ID {
		t.Fatalf("opened twice: %+v %v", again, err)
	}
	other, err := s.CreateProject("other", "/other")
	must(t, err)
	if existing, err := s.OpenWorktree(parent.ID, "x", "/other"); !errors.Is(err, ErrPathInUse) || existing.ID != other.ID {
		t.Fatalf("took another project's folder: %+v %v", existing, err)
	}
	if _, err := s.OpenWorktree(child.ID, "x", "/deeper"); err == nil {
		t.Fatal("a worktree has worktrees")
	}
}

func TestWorktreeFollowsItsProject(t *testing.T) {
	s := testStore(t)
	parent, child := worktreeFixture(t, s)
	// Options set from either side reach both.
	must(t, s.SetProjectRunMode(child.ID, RunManual))
	must(t, s.SetWorktreeSetup(child.ID, "npm ci"))
	for _, id := range []int64{parent.ID, child.ID} {
		p, err := s.GetProject(id)
		must(t, err)
		if p.RunMode != RunManual || p.Prompt != "standing" || p.WorktreeSetup != "npm ci" {
			t.Fatalf("project %d: %+v", id, p)
		}
	}
	must(t, s.SetSessionStatus("fix-task", StatusRunning))
	if busy, err := s.HasProjectWork(parent.ID); err != nil || !busy {
		t.Fatalf("busy = %v %v", busy, err)
	}
	must(t, s.SetSessionStatus("fix-task", StatusIdle))
	stats, err := s.ProjectStats(parent.ID)
	must(t, err)
	if stats.Sessions != 2 {
		t.Fatalf("stats: %+v", stats)
	}
	daily, err := s.ProjectDailyMetrics(parent.ID)
	must(t, err)
	if len(daily) != 1 || daily[0].Sessions != 2 {
		t.Fatalf("daily: %+v", daily)
	}
	must(t, s.SetSessionDone("fix-task", true))
	done, err := s.ListSessions(SessionFilter{ProjectID: parent.ID, OnlyDone: true})
	must(t, err)
	if len(done) != 1 || done[0].ID != "fix-task" {
		t.Fatalf("archived tasks: %+v", done)
	}

	must(t, s.SetProjectArchived(parent.ID, true))
	if p, _ := s.GetProject(child.ID); p.ArchivedAt == 0 {
		t.Fatal("worktree not archived")
	}
	if list, _ := s.ArchivedProjects(); len(list) != 1 {
		t.Fatalf("archived: %+v", list)
	}
	must(t, s.SetProjectArchived(parent.ID, false))
	must(t, s.DeleteProject(parent.ID))
	if _, err := s.GetProject(child.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("worktree outlived its project: %v", err)
	}
}

func TestAddingAWorktreeFolderMakesItAProject(t *testing.T) {
	s := testStore(t)
	parent, child := worktreeFixture(t, s)
	p, err := s.CreateProject("fix", "/repo-fix")
	must(t, err)
	if p.ID != child.ID || p.ParentProjectID != 0 || p.Name != "fix" || p.Prompt != "standing" {
		t.Fatalf("promoted: %+v", p)
	}
	if _, err := s.CreateProject("again", "/repo-fix"); !errors.Is(err, ErrPathInUse) {
		t.Fatalf("added twice: %v", err)
	}
	if list, _ := s.ListProjects(); len(list) != 2 || list[0].ID != p.ID || list[1].ID != parent.ID {
		t.Fatalf("projects: %+v", list)
	}
}

func TestMoveSessionRemembersWhereItRan(t *testing.T) {
	s := testStore(t)
	parent, child := worktreeFixture(t, s)
	must(t, s.CreateSession(&Session{ID: "thread", ProjectID: parent.ID, Provider: "fake", Model: "m", ParentID: "main-task"}))
	check := func(id string, project int64, from string) {
		t.Helper()
		v, err := s.GetSession(id)
		must(t, err)
		if v.ProjectID != project || v.MovedFrom != from {
			t.Fatalf("%s: project %d moved from %q", id, v.ProjectID, v.MovedFrom)
		}
	}
	// A task that never ran has no conversation to carry.
	must(t, s.MoveSession("main-task", child.ID))
	check("main-task", child.ID, "")
	check("thread", child.ID, "")
	must(t, s.MoveSession("main-task", parent.ID))

	_, err := s.StartTurn("main-task", "m", "")
	must(t, err)
	must(t, s.SetWorktreeOffer("main-task", "/repo-fix"))
	must(t, s.MoveSession("main-task", child.ID))
	check("main-task", child.ID, "/repo")
	if v, _ := s.GetSession("main-task"); v.WorktreeOffer != "" {
		t.Fatal("the offer outlived the move")
	}
	// Moving on before running still names the folder the provider knows.
	third, err := s.OpenWorktree(parent.ID, "third", "/third")
	must(t, err)
	must(t, s.MoveSession("main-task", third.ID))
	check("main-task", third.ID, "/repo")
	must(t, s.MoveSession("main-task", parent.ID))
	check("main-task", parent.ID, "")

	must(t, s.MoveSession("main-task", child.ID))
	must(t, s.SetSessionMoved("main-task", "new-id"))
	check("main-task", child.ID, "")
	must(t, s.CloseWorktree(child.ID))
	check("main-task", parent.ID, "/repo-fix")
	check("fix-task", parent.ID, "")
}

func TestMoveProjectTakesItsWorktrees(t *testing.T) {
	source, target := testStore(t), testStore(t)
	moveFixture(t, target, "/target", "target-task")
	parent, child := worktreeFixture(t, source)
	if _, err := source.MoveProjectTo(target, child.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a worktree moved on its own: %v", err)
	}
	id, err := source.MoveProjectTo(target, parent.ID)
	must(t, err)
	if _, err := source.GetProject(child.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("worktree left behind: %v", err)
	}
	list, err := target.ListProjects()
	must(t, err)
	for _, p := range list {
		if p.ID == id && len(p.Worktrees) == 1 && p.Worktrees[0].Path == "/repo-fix" &&
			len(p.Worktrees[0].RecentSessions) == 1 && p.RecentSessions[0].ID == "main-task" {
			return
		}
	}
	t.Fatalf("moved projects: %+v", list)
}
