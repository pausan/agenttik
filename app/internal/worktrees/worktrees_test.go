package worktrees

import (
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestReadsWorktreesFromDisk(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, fix, inside := filepath.Join(base, "main"), filepath.Join(base, "fix"), filepath.Join(base, "main", "inside")
	git(t, base, "init", "-q", "-b", "trunk", "main")
	if got := Linked(main); len(got) != 0 {
		t.Fatalf("a new repository has worktrees: %v", got)
	}
	git(t, main, "commit", "-q", "--allow-empty", "-m", "one")
	git(t, main, "worktree", "add", "-q", "-b", "feature/fix", fix)
	git(t, main, "worktree", "add", "-q", "--detach", inside)
	for _, root := range []string{main, fix} {
		if got := Linked(root); len(got) != 2 || !slices.Contains(got, fix) || !slices.Contains(got, inside) {
			t.Fatalf("from %s: %v", root, got)
		}
	}
	if got := Branch(main); got != "trunk" {
		t.Fatalf("main is on %q", got)
	}
	if got := Branch(fix); got != "feature/fix" {
		t.Fatalf("fix is on %q", got)
	}
	if got := Branch(inside); len(got) != 7 {
		t.Fatalf("detached is on %q", got)
	}
	if got := Others(main); len(got) != 2 {
		t.Fatalf("others from main: %v", got)
	}
	if got := Others(fix); len(got) != 2 || got[0] != main || got[1] != inside {
		t.Fatalf("others from fix: %v", got)
	}
	if !Same(main, inside) || Same(main, base) {
		t.Fatal("repositories told apart wrongly")
	}
	git(t, main, "worktree", "lock", inside)
	if got := Linked(main); !slices.Equal(got, []string{fix}) {
		t.Fatalf("with one locked: %v", got)
	}
	if Branch(base) != "" || Linked(base) != nil {
		t.Fatal("a plain folder is a repository")
	}
}
