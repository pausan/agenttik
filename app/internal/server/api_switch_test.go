package server

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/runner"
	"github.com/pausan/agenttik/app/internal/store"
)

// switchRepo is a repository on main with an unrelated user stash, and a
// feature branch that rewrites most files.
type switchRepo struct {
	t        *testing.T
	s        *Server
	root     string
	url      string
	provider *conflictProvider
}

const switchLines = "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"

func newSwitchRepo(t *testing.T) *switchRepo {
	t.Helper()
	s, st := newTestServer(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &switchRepo{t: t, s: s, root: root, provider: &conflictProvider{}}
	r.git("init", "-b", "main")
	r.git("config", "user.name", "Test")
	r.git("config", "user.email", "test@example.com")
	r.write(".gitignore", ".env\n")
	r.write("file.txt", switchLines)
	r.write("same.txt", "same\n")
	r.write("deleted.txt", "base\n")
	r.git("add", ".")
	r.git("commit", "-m", "base")
	r.git("switch", "-c", "feature")
	r.write(".gitignore", "build\n")
	r.write("file.txt", strings.Replace(switchLines, "one\n", "ONE\n", 1))
	r.write("arrives.txt", "from feature\n")
	r.git("rm", "-q", "deleted.txt")
	r.git("add", ".")
	r.git("commit", "-m", "feature")
	r.git("switch", "main")
	r.write("same.txt", "user stash\n")
	r.git("stash", "push")
	r.write(".env", "secret\n")
	p, err := st.CreateProject("switch", root)
	if err != nil {
		t.Fatal(err)
	}
	r.url = "/api/projects/" + itoa(p.ID) + "/branches/switch"
	s.registry = agent.NewRegistry(r.provider)
	s.runner = runner.New(st, s.registry, runner.NewHub())
	choice := store.ActionModel{Provider: "fake", Model: "fake-careful", Effort: "high"}
	if err := st.SetActionModel("merge", &choice); err != nil {
		t.Fatal(err)
	}
	r.provider.resolve = func(agent.TurnRequest) error { return errors.New("unexpected model call") }
	return r
}

func (r *switchRepo) git(args ...string) string {
	r.t.Helper()
	out, err := runGit(r.root, args...)
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func (r *switchRepo) write(path, content string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(r.root, path)), 0700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.root, path), []byte(content), 0600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *switchRepo) want(path, content string) {
	r.t.Helper()
	got, err := os.ReadFile(filepath.Join(r.root, path))
	if err != nil || string(got) != content {
		r.t.Fatalf("%s: %q, %v; want %q", path, got, err, content)
	}
}

// state is everything a cancelled or failed switch must leave as it was.
func (r *switchRepo) state() string {
	r.t.Helper()
	parts := []string{
		r.git("rev-parse", "HEAD"), r.git("branch", "--show-current"), r.git("branch", "-vv"),
		r.git("diff", "--cached", "--binary"), r.git("diff", "--binary"),
		r.git("status", "--porcelain", "--untracked-files=all", "--ignored"), r.git("stash", "list", "--format=%H"),
	}
	for _, path := range strings.Fields(r.git("ls-files", "--others")) {
		content, err := os.ReadFile(filepath.Join(r.root, path))
		if err != nil {
			r.t.Fatal(err)
		}
		parts = append(parts, path+"="+string(content))
	}
	return strings.Join(parts, "\n--\n")
}

func (r *switchRepo) request(body map[string]any, want int) (switchResult, string) {
	r.t.Helper()
	res := do(r.t, r.s, "POST", r.url, body)
	if res.StatusCode != want {
		b, _ := io.ReadAll(res.Body)
		r.t.Fatalf("switch: %d %s, want %d", res.StatusCode, b, want)
	}
	if want == 200 {
		return decode[switchResult](r.t, res), ""
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return switchResult{}, string(b)
}

func (r *switchRepo) unchanged(before string) {
	r.t.Helper()
	if after := r.state(); after != before {
		r.t.Fatalf("checkout changed\nbefore:\n%s\n\nafter:\n%s", before, after)
	}
}

func TestSwitchCarriesUnrelatedChanges(t *testing.T) {
	r := newSwitchRepo(t)
	r.write("same.txt", "edited\n")
	stashes := r.git("stash", "list")
	r.request(map[string]any{"branch": "feature"}, 204)
	r.want("same.txt", "edited\n")
	if r.git("branch", "--show-current") != "feature" || r.git("stash", "list") != stashes {
		t.Fatal("a plain switch did not carry the change")
	}
}

func TestSwitchStashesAndRestoresChanges(t *testing.T) {
	r := newSwitchRepo(t)
	r.write("file.txt", strings.Replace(switchLines, "ten\n", "TEN\n", 1))
	r.git("add", "file.txt")
	r.write("same.txt", "unstaged\n")
	r.write("notes/new.txt", "untracked\n")
	stashes := r.git("stash", "list", "--format=%H")
	result, _ := r.request(map[string]any{"branch": "feature"}, 200)
	if len(result.Conflicts) > 0 || !strings.Contains(result.Message, "stashed and restored") {
		t.Fatalf("%+v", result)
	}
	r.want("file.txt", strings.NewReplacer("one\n", "ONE\n", "ten\n", "TEN\n").Replace(switchLines))
	r.want("same.txt", "unstaged\n")
	r.want("notes/new.txt", "untracked\n")
	r.want("arrives.txt", "from feature\n")
	if r.git("branch", "--show-current") != "feature" || r.git("stash", "list", "--format=%H") != stashes {
		t.Fatal("wrong branch or stashes")
	}
	if r.git("diff", "--cached", "--name-only") != "file.txt" || r.git("diff", "--name-only") != "same.txt" {
		t.Fatal("staging split was lost")
	}
}

func TestSwitchTakesIdenticalUntrackedFile(t *testing.T) {
	r := newSwitchRepo(t)
	r.write("arrives.txt", "from feature\n")
	r.write("same.txt", "unstaged\n")
	stashes := r.git("stash", "list", "--format=%H")
	r.request(map[string]any{"branch": "feature"}, 200)
	if r.git("diff", "HEAD", "--name-only") != "same.txt" || r.git("stash", "list", "--format=%H") != stashes {
		t.Fatal(r.git("status", "--porcelain"))
	}
}

func dirtyConflicts(r *switchRepo) {
	r.write("file.txt", strings.Replace(switchLines, "one\n", "staged one\n", 1))
	r.write("added.txt", "staged addition\n")
	r.git("add", "file.txt", "added.txt")
	r.write("file.txt", strings.Replace(switchLines, "one\n", "my one\n", 1))
	r.write("same.txt", "mine\n")
	r.write("deleted.txt", "mine, deleted there\n")
	r.write("arrives.txt", "mine, untracked\n")
	r.write("build", "untracked here, ignored there\n")
}

var switchConflicts = []string{"arrives.txt", "deleted.txt", "file.txt"}

func TestSwitchConflictsPutEverythingBack(t *testing.T) {
	for _, detached := range []bool{false, true} {
		r := newSwitchRepo(t)
		if detached {
			r.git("switch", "--detach")
		}
		dirtyConflicts(r)
		before := r.state()
		result, _ := r.request(map[string]any{"branch": "feature"}, 200)
		if !slices.Equal(result.Conflicts, switchConflicts) || result.Message != "" {
			t.Fatalf("%+v", result)
		}
		r.unchanged(before)
		if r.provider.calls != 0 {
			t.Fatal("asked the model without consent")
		}
	}
}

func TestSwitchResolvesConflicts(t *testing.T) {
	r := newSwitchRepo(t)
	dirtyConflicts(r)
	r.provider.resolve = func(req agent.TurnRequest) error {
		if req.WorkDir != r.root || !req.Isolated || !strings.Contains(req.Prompt, `["arrives.txt","deleted.txt","file.txt"]`) {
			t.Errorf("wrong request: %+v", req)
		}
		for _, path := range []string{"arrives.txt", "file.txt"} {
			if content, _ := os.ReadFile(filepath.Join(r.root, path)); !strings.Contains(string(content), "<<<<<<<") {
				t.Errorf("%s has no conflict markers: %s", path, content)
			}
			// Trailing spaces are the user's business in unfinished work.
			r.write(path, "resolved  \n")
		}
		return os.Remove(filepath.Join(r.root, "deleted.txt"))
	}
	result, _ := r.request(map[string]any{"branch": "feature", "resolve": true}, 200)
	if !strings.Contains(result.Message, "AI solved conflicts in arrives.txt, deleted.txt, file.txt") {
		t.Fatalf("%+v", result)
	}
	r.want("file.txt", "resolved  \n")
	r.want("arrives.txt", "resolved  \n")
	r.want("same.txt", "mine\n")
	r.want("added.txt", "staged addition\n")
	r.want("build", "untracked here, ignored there\n")
	r.want(".env", "secret\n")
	if r.git("branch", "--show-current") != "feature" || r.git("diff", "--cached", "--name-only") != "" {
		t.Fatal(r.git("status"))
	}
	if r.git("show", "stash@{0}:file.txt")+"\n" != strings.Replace(switchLines, "one\n", "my one\n", 1) {
		t.Fatal("the original changes were not kept")
	}
}

func TestSwitchFailedResolutionPutsEverythingBack(t *testing.T) {
	for name, resolve := range map[string]func(*switchRepo) error{
		"model error":  func(*switchRepo) error { return errors.New("model unavailable") },
		"markers left": func(*switchRepo) error { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := newSwitchRepo(t)
			dirtyConflicts(r)
			before := r.state()
			r.provider.resolve = func(agent.TurnRequest) error { return resolve(r) }
			r.request(map[string]any{"branch": "feature", "resolve": true}, 400)
			if r.provider.calls != 1 {
				t.Fatal("model was not asked")
			}
			r.unchanged(before)
		})
	}
}

func TestSwitchKeepsEditsMadeWhileResolving(t *testing.T) {
	r := newSwitchRepo(t)
	dirtyConflicts(r)
	r.provider.resolve = func(agent.TurnRequest) error {
		r.write("same.txt", "typed meanwhile\n")
		return errors.New("model unavailable")
	}
	_, message := r.request(map[string]any{"branch": "feature", "resolve": true}, 400)
	if !strings.Contains(message, "nothing was undone") {
		t.Fatal(message)
	}
	r.want("same.txt", "typed meanwhile\n")
	if r.git("show", "stash@{0}:same.txt") != "mine" {
		t.Fatal("the original changes were not kept")
	}
}

func TestSwitchRefusedByGitKeepsChanges(t *testing.T) {
	r := newSwitchRepo(t)
	dirtyConflicts(r)
	r.git("worktree", "add", t.TempDir(), "feature")
	before := r.state()
	r.request(map[string]any{"branch": "feature"}, 400)
	r.unchanged(before)
}

func TestSwitchRemoteConflictsPutEverythingBack(t *testing.T) {
	r := newSwitchRepo(t)
	remote := t.TempDir()
	if _, err := runGit(remote, "init", "--bare"); err != nil {
		t.Fatal(err)
	}
	r.git("remote", "add", "origin", remote)
	r.git("push", "origin", "feature", "feature:main")
	feature := r.git("rev-parse", "feature")
	r.git("branch", "-D", "feature")
	r.git("fetch", "origin")
	request := func(branch string) {
		t.Helper()
		before := r.state()
		result, _ := r.request(map[string]any{"branch": branch, "remote": "origin"}, 200)
		if !slices.Equal(result.Conflicts, switchConflicts) {
			t.Fatalf("%s: %+v", branch, result)
		}
		r.unchanged(before)
	}
	dirtyConflicts(r)
	request("feature") // would create the branch
	r.git("branch", "--no-track", "feature", "main")
	request("feature") // switches, then cannot fast-forward
	request("main")    // is already there, and cannot fast-forward

	r.provider.resolve = func(agent.TurnRequest) error {
		for _, path := range switchConflicts {
			r.write(path, "resolved\n")
		}
		return nil
	}
	r.request(map[string]any{"branch": "feature", "remote": "origin", "resolve": true}, 200)
	if r.git("rev-parse", "HEAD") != feature || r.git("rev-parse", "--abbrev-ref", "@{upstream}") != "origin/feature" {
		t.Fatal("remote branch was not synced")
	}
	r.want("deleted.txt", "resolved\n")
}
