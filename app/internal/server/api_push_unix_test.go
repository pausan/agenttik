//go:build !windows

package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPushReleasesLockWhenHookKeepsOutputOpen(t *testing.T) {
	s, st := newTestServer(t)
	root, remote, hooks := t.TempDir(), t.TempDir(), t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := runGit(dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	git(remote, "init", "--bare")
	git(root, "init", "-b", "main")
	git(root, "config", "core.hooksPath", hooks)
	git(root, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "initial")
	git(root, "remote", "add", "origin", remote)
	// Outlive the test request timeout while inheriting Git's output pipes.
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\nsleep 7 </dev/null &\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject("push with background hook", root)
	if err != nil {
		t.Fatal(err)
	}
	url := "/api/projects/" + itoa(p.ID) + "/branches/"
	resp := do(t, s, "POST", url+"push", map[string]any{"branch": "main", "setUpstream": true})
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("push status = %d, want 204", resp.StatusCode)
	}
	if git(remote, "rev-parse", "refs/heads/main") != git(root, "rev-parse", "HEAD") {
		t.Fatal("push did not update the remote")
	}
	resp = do(t, s, "POST", url+"switch", map[string]string{"branch": "main"})
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("switch after push status = %d, want 204", resp.StatusCode)
	}
}
