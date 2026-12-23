package server

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pausan/agenttik/app/internal/runner"
	"github.com/pausan/agenttik/app/internal/store"
)

// worktreeRepo is a repository with one commit, and git to run in it.
func worktreeRepo(t *testing.T) (root string, git func(dir string, args ...string) string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(base, "repo")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	git = func(dir string, args ...string) string {
		t.Helper()
		out, err := runGit(dir, append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	git(root, "init", "-b", "main")
	writeTo(t, filepath.Join(root, "file.txt"), "one\n")
	git(root, "add", ".")
	git(root, "commit", "-m", "one")
	return root, git
}

func writeTo(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

type openedWorktree struct {
	ProjectID int64  `json:"project_id"`
	Path      string `json:"path"`
	Branch    string `json:"branch"`
	Terminal  string `json:"terminal"`
	Warning   string `json:"warning"`
}

func wantStatus(t *testing.T, resp *http.Response, want int) *http.Response {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("status %d, want %d: %s", resp.StatusCode, want, decode[apiError](t, resp).Error)
	}
	return resp
}

func TestWorktreeLifecycle(t *testing.T) {
	s, st := newTestServer(t)
	root, git := worktreeRepo(t)
	p, err := st.CreateProject("repo", root)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/projects/" + itoa(p.ID)
	list := func() []worktree {
		t.Helper()
		return decode[[]worktree](t, wantStatus(t, do(t, s, "GET", base+"/worktrees", nil), 200))
	}
	if got := list(); len(got) != 1 || !got[0].Own || !got[0].Main || got[0].Branch != "main" {
		t.Fatalf("one folder: %+v", got)
	}

	// Make one. A plain folder name lands beside the project.
	add := map[string]any{"branch": "feat/login", "from": "main", "folder": "repo-login", "setup": ""}
	opened := decode[openedWorktree](t, wantStatus(t, do(t, s, "POST", base+"/worktrees", add), 200))
	dir := filepath.Join(filepath.Dir(root), "repo-login")
	if opened.Path != dir || opened.Branch != "feat/login" || opened.ProjectID == 0 || opened.Terminal != "" {
		t.Fatalf("opened: %+v", opened)
	}
	for _, bad := range []map[string]any{
		add,
		{"branch": "--force", "folder": "x"},
		{"branch": "ok", "folder": "x", "from": "--orphan"},
		{"branch": "ok"},
		{"branch": "ok", "folder": "repo-login"},
		{"path": filepath.Dir(root)},
	} {
		wantStatus(t, do(t, s, "POST", base+"/worktrees", bad), 400)
	}

	// The opened worktree answers for its own folder.
	child := "/api/projects/" + itoa(opened.ProjectID)
	writeTo(t, filepath.Join(dir, "file.txt"), "two\n")
	git(dir, "commit", "-am", "two")
	writeTo(t, filepath.Join(dir, "new.txt"), "new\n")
	if got := decode[[]changedFile](t, do(t, s, "GET", child+"/changes", nil)); len(got) != 1 || got[0].Path != "new.txt" {
		t.Fatalf("changes: %+v", got)
	}
	if got := decode[projectLog](t, do(t, s, "GET", child+"/log", nil)); got.Commits[0].Subject != "two" {
		t.Fatalf("log: %+v", got)
	}
	got := list()
	if len(got) != 2 || got[1].ProjectID != opened.ProjectID || got[1].Changed != 1 || got[1].Ahead != 1 || got[1].Behind != 0 {
		t.Fatalf("worktrees: %+v", got)
	}
	projects := decode[[]store.Project](t, do(t, s, "GET", "/api/projects", nil))
	if len(projects) != 1 || projects[0].WorktreeCount != 1 || projects[0].Branch != "main" ||
		len(projects[0].Worktrees) != 1 || projects[0].Worktrees[0].Branch != "feat/login" || projects[0].Worktrees[0].Missing {
		t.Fatalf("projects: %+v", projects)
	}
	wantStatus(t, do(t, s, "PATCH", child, map[string]string{"name": "x"}), 400)
	wantStatus(t, do(t, s, "DELETE", child, nil), 400)

	// Tasks move between the folders and keep a worktree from being removed.
	if err := st.CreateSession(&store.Session{ID: "task", ProjectID: p.ID, Provider: "fake", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	moved := decode[store.Session](t, wantStatus(t, do(t, s, "POST", child+"/move-task", map[string]string{"session_id": "task"}), 200))
	if moved.ProjectID != opened.ProjectID || moved.ProjectPath != dir {
		t.Fatalf("moved: %+v", moved)
	}
	elsewhere, err := st.CreateProject("elsewhere", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, do(t, s, "POST", "/api/projects/"+itoa(elsewhere.ID)+"/move-task", map[string]string{"session_id": "task"}), 400)
	remove := func(path string, force bool, want int) *http.Response {
		t.Helper()
		return wantStatus(t, do(t, s, "DELETE", base+"/worktrees", map[string]any{"path": path, "force": force}), want)
	}
	wantStatus(t, do(t, s, "PATCH", "/api/sessions/task", map[string]any{"title": "T"}), 200)
	remove(dir, true, 409)
	if err := st.SetSessionDone("task", true); err != nil {
		t.Fatal(err)
	}
	remove(root, true, 400)
	// Uncommitted files are only lost once confirmed.
	if got := decode[map[string]any](t, remove(dir, false, 200)); got["confirmForce"] != true || got["changed"] != float64(1) {
		t.Fatalf("unconfirmed: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal("removed without asking")
	}
	remove(dir, true, 200)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("folder still there: %v", err)
	}
	if git(root, "branch", "--list", "feat/login") == "" {
		t.Fatal("the branch went with the folder")
	}
	if task, err := st.GetSession("task"); err != nil || task.ProjectID != p.ID {
		t.Fatalf("archived task: %+v %v", task, err)
	}
	if got := list(); len(got) != 1 {
		t.Fatalf("after removal: %+v", got)
	}
}

// Two projects on one repository keep their own tasks, but can be looked at.
func TestWorktreeThatIsAProjectOfItsOwn(t *testing.T) {
	s, st := newTestServer(t)
	root, git := worktreeRepo(t)
	dir := filepath.Join(filepath.Dir(root), "other")
	git(root, "worktree", "add", "-b", "other", dir)
	p, _ := st.CreateProject("repo", root)
	other, err := st.CreateProject("other", dir)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/projects/" + itoa(p.ID)
	got := decode[[]worktree](t, do(t, s, "GET", base+"/worktrees", nil))
	if len(got) != 2 || !got[1].External || got[1].ProjectID != other.ID {
		t.Fatalf("worktrees: %+v", got)
	}
	if opened := decode[openedWorktree](t, wantStatus(t, do(t, s, "POST", base+"/worktrees", map[string]string{"path": dir}), 200)); opened.ProjectID != other.ID {
		t.Fatalf("opened: %+v", opened)
	}
	wantStatus(t, do(t, s, "DELETE", base+"/worktrees", map[string]string{"path": dir}), 400)
	if err := st.SetProjectArchived(other.ID, true); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, do(t, s, "POST", base+"/worktrees", map[string]string{"path": dir}), 409)
}

func TestWorktreeSetupRunsInATerminal(t *testing.T) {
	s, st := newTestServer(t)
	root, _ := worktreeRepo(t)
	p, _ := st.CreateProject("repo", root)
	probe, err := s.terminals.Open(p.ID, root, 80, 24)
	if err != nil {
		t.Skipf("no pseudo-terminal available here: %v", err)
	}
	s.terminals.Close(probe.ID)
	opened := decode[openedWorktree](t, wantStatus(t, do(t, s, "POST", "/api/projects/"+itoa(p.ID)+"/worktrees",
		map[string]any{"branch": "b", "folder": "repo-b", "setup": "echo ok > ready.txt"}), 200))
	t.Cleanup(func() { s.terminals.Close(opened.Terminal) })
	if opened.Terminal == "" || opened.Warning != "" {
		t.Fatalf("opened: %+v", opened)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, _ := os.ReadFile(filepath.Join(opened.Path, "ready.txt")); strings.TrimSpace(string(data)) == "ok" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the setup command did not run")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if saved, _ := st.GetProject(p.ID); saved.WorktreeSetup != "echo ok > ready.txt" {
		t.Fatalf("saved: %q", saved.WorktreeSetup)
	}
}

// A worktree inside the project folder is not one more repository in it.
func TestRepositoriesLeaveOutWorktrees(t *testing.T) {
	root, git := worktreeRepo(t)
	git(root, "worktree", "add", "--detach", filepath.Join(root, "trees", "one"))
	git(root, "init", filepath.Join(root, "nested"))
	repos, err := repositoriesIn(root)
	if err != nil || !reflect.DeepEqual(repos, []string{".", "nested"}) {
		t.Fatalf("repositories: %v %v", repos, err)
	}
}

// A commit in a linked worktree writes nothing under its folder.
func TestWatcherHearsCommitsInAWorktree(t *testing.T) {
	root, git := worktreeRepo(t)
	dir := filepath.Join(filepath.Dir(root), "linked")
	git(root, "worktree", "add", "-b", "linked", dir)
	hub := runner.NewHub()
	events, unsubscribe := hub.SubscribeMany([]string{runner.FilesTopic(7)})
	defer unsubscribe()
	release := newWatchers(hub).acquire(7, dir)
	defer release()
	deadline := time.After(10 * time.Second)
	// The watcher starts in the background, so commit until one is heard.
	for {
		git(dir, "commit", "--allow-empty", "-m", "more")
		select {
		case <-events:
			return
		case <-time.After(time.Second):
		case <-deadline:
			t.Fatal("commits went unheard")
		}
	}
}

func TestFlatViewNumbersWorktrees(t *testing.T) {
	s := profileServer(t)
	work := decode[Profile](t, do(t, s, "POST", "/api/profiles", map[string]string{"name": "Work"}))
	root, _ := worktreeRepo(t)
	do(t, s, "POST", "/api/projects?profile="+work.ID, map[string]string{"path": root, "name": "Repo"})
	p := flatNamed(t, flatProjects(t, s), "Repo", "Work")
	opened := decode[openedWorktree](t, wantStatus(t, do(t, s, "POST", "/api/projects/"+itoa(p.ID)+"/worktrees?profile=all",
		map[string]string{"branch": "b", "folder": "repo-b"}), 200))
	p = flatNamed(t, flatProjects(t, s), "Repo", "Work")
	if len(p.Worktrees) != 1 || p.Worktrees[0].ID != opened.ProjectID || p.Worktrees[0].ParentProjectID != p.ID {
		t.Fatalf("opened %d under %+v", opened.ProjectID, p)
	}
	got := decode[store.Project](t, wantStatus(t, do(t, s, "GET", "/api/projects/"+itoa(opened.ProjectID)+"?profile=all", nil), 200))
	if got.Path != opened.Path || got.ParentProjectID != p.ID {
		t.Fatalf("worktree: %+v", got)
	}
}
