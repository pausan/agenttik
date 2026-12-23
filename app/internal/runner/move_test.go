package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/store"
)

type movingProvider struct {
	*fakeProvider
	id  string
	err error
}

func (m movingProvider) MoveConversation(context.Context, string, string, string) (string, error) {
	return m.id, m.err
}

// openWorktree puts a worktree under the task's project.
func openWorktree(t *testing.T, st *store.Store, sess *store.Session) *store.Project {
	t.Helper()
	path := t.TempDir()
	p, err := st.OpenWorktree(sess.ProjectID, "fix", path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMovedTaskGoesOnInItsNewFolder(t *testing.T) {
	fp := &fakeProvider{script: script("main")}
	r, st, sess := setup(t, movingProvider{fp, "prov-moved", nil})
	turn(t, r, sess.ID, "please look at x")
	from := fp.lastReq.WorkDir
	target := openWorktree(t, st, sess)
	if err := r.MoveTask(sess.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	fp.script = script("after")
	turn(t, r, sess.ID, "carry on")
	req := fp.lastReq
	if req.WorkDir != target.Path || req.ProviderSessionID != "prov-moved" {
		t.Fatalf("request after the move: %+v", req)
	}
	if !strings.Contains(req.Prompt, "You now work in "+target.Path+", not in "+from) ||
		!strings.HasSuffix(req.Prompt, "carry on") || strings.Contains(req.Prompt, "<conversation>") {
		t.Fatalf("prompt: %q", req.Prompt)
	}
	messages, _ := st.ListMessages(sess.ID)
	if messages[2].Role != store.RoleMoved || messages[2].Content != target.Path || messages[3].Content != "carry on" {
		t.Fatalf("transcript: %+v", messages)
	}
	// It is told once.
	turn(t, r, sess.ID, "and then?")
	if fp.lastReq.Prompt != "and then?" || fp.lastReq.ProviderSessionID != "prov-after" {
		t.Fatalf("second turn: %+v", fp.lastReq)
	}
}

func TestMoveWithoutAConversationToTakeHandsOverTheTranscript(t *testing.T) {
	fp := &fakeProvider{script: script("the answer")}
	for name, provider := range map[string]agent.Provider{
		"cannot move": fp,
		"move failed": movingProvider{fp, "", errors.New("no such conversation")},
	} {
		t.Run(name, func(t *testing.T) {
			r, st, sess := setup(t, provider)
			turn(t, r, sess.ID, "please look at x")
			if err := r.MoveTask(sess.ID, openWorktree(t, st, sess).ID); err != nil {
				t.Fatal(err)
			}
			turn(t, r, sess.ID, "carry on")
			if req := fp.lastReq; req.ProviderSessionID != "" || !strings.Contains(req.Prompt, "<moved>") ||
				!strings.Contains(req.Prompt, "User: please look at x\n\nAssistant: the answer") {
				t.Fatalf("request: %+v", req)
			}
		})
	}
}

func TestMoveTaskRefusals(t *testing.T) {
	fp := &fakeProvider{script: script("main"), gate: make(chan struct{})}
	r, st, sess := setup(t, fp)
	target := openWorktree(t, st, sess)
	other, err := st.CreateProject("other", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MoveTask(sess.ID, other.ID); !errors.Is(err, ErrOtherProject) {
		t.Fatalf("moved to another project: %v", err)
	}
	if _, err := r.Send(sess.ID, "go"); err != nil {
		t.Fatal(err)
	}
	if err := r.MoveTask(sess.ID, target.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("moved while running: %v", err)
	}
	close(fp.gate)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "turn to finish")
	thread := derived(t, st, sess, "thread-1", sess.ID, "")
	if err := r.MoveTask(thread.ID, target.ID); !errors.Is(err, ErrOtherProject) {
		t.Fatalf("moved a thread away from its task: %v", err)
	}
}

// A task's waiting prompts run where it went, though its old queue is paused.
func TestMovedTaskRunsItsQueueInTheNewFolder(t *testing.T) {
	fp := &fakeProvider{script: script("main")}
	r, st, sess := setup(t, fp)
	target := openWorktree(t, st, sess)
	if err := r.SetProjectQueuePaused(sess.ProjectID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Enqueue(sess.ID, "waiting"); err != nil {
		t.Fatal(err)
	}
	if err := r.MoveTask(sess.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { n, _ := st.QueueCount(sess.ID); return n == 0 && !r.Running(sess.ID) }, "the queue to run")
	if fp.lastReq.WorkDir != target.Path {
		t.Fatalf("ran in %s", fp.lastReq.WorkDir)
	}
}

func TestOfferToMoveToAWorktreeTheTaskMade(t *testing.T) {
	fp := &fakeProvider{}
	r, st, sess := setup(t, fp)
	sess, _ = st.GetSession(sess.ID)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = sess.ProjectPath
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "one")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer := func(folder, tool string) string {
		t.Helper()
		fp.gate = make(chan struct{})
		fp.script = []agent.Event{{Type: agent.EventToolUse, Tool: &agent.ToolEvent{Name: "Bash", Input: tool}}}
		if _, err := r.Send(sess.ID, "go"); err != nil {
			t.Fatal(err)
		}
		git("worktree", "add", "-q", "--detach", filepath.Join(base, folder))
		close(fp.gate)
		waitFor(t, func() bool { return !r.Running(sess.ID) }, "turn to finish")
		got, err := st.GetSession(sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.WorktreeOffer
	}
	if got := offer("elsewhere", "ls"); got != "" {
		t.Fatalf("offered another task's worktree: %q", got)
	}
	if got := offer("fix-login", "git worktree add ../fix-login"); got != filepath.Join(base, "fix-login") {
		t.Fatalf("offer = %q", got)
	}
	if err := os.RemoveAll(filepath.Join(base, "fix-login")); err != nil {
		t.Fatal(err)
	}
}
