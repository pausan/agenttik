package runner

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/store"
	"github.com/pausan/agenttik/app/internal/worktrees"
)

// ErrOtherProject is a task asked to move out of its repository.
var ErrOtherProject = errors.New("a task can only move between the worktrees of its project")

// MoveTask puts an idle task under another worktree of its project. Its next
// turn runs there and goes on with the conversation; files stay where they
// are. See specs/104-worktrees.md.
func (r *Runner) MoveTask(id string, projectID int64) error {
	from, err := r.moveTask(id, projectID)
	if err != nil || from == projectID {
		return err
	}
	// Its waiting prompts are in another queue now, and no longer in the old.
	go r.schedule(projectID)
	go r.schedule(from)
	return nil
}

func (r *Runner) moveTask(id string, projectID int64) (from int64, err error) {
	r.transfer.Lock()
	defer r.transfer.Unlock()
	sess, err := r.store.GetSession(id)
	if err != nil {
		return 0, err
	}
	if sess.ParentID != "" {
		return 0, ErrOtherProject
	}
	source, err := r.store.GetProject(sess.ProjectID)
	if err != nil {
		return 0, err
	}
	target, err := r.store.GetProject(projectID)
	if err != nil {
		return 0, err
	}
	if root(source) != root(target) {
		return 0, ErrOtherProject
	}
	if source.ID == target.ID {
		return source.ID, nil
	}
	threads, err := r.store.ListThreads(id)
	if err != nil {
		return 0, err
	}
	if r.Running(id) || slices.ContainsFunc(threads, func(t store.ThreadRef) bool { return r.Running(t.ID) }) {
		return 0, ErrBusy
	}
	if err := r.store.MoveSession(id, projectID); err != nil {
		return 0, err
	}
	if hasRun, err := r.store.HasTurns(id); err == nil && hasRun {
		_, _ = r.store.AddMessage(id, 0, store.RoleMoved, target.Path)
	}
	return source.ID, nil
}

// root is the project a worktree belongs to, or the project itself.
func root(p *store.Project) int64 {
	if p.ParentProjectID != 0 {
		return p.ParentProjectID
	}
	return p.ID
}

// followMove readies the conversation of a task that moved since its last
// turn, and answers what the agent is told about it. A provider that cannot
// take a conversation to another folder starts a new one, which is handed the
// transcript like any other that cannot be resumed.
func (r *Runner) followMove(sess *store.Session, provider agent.Provider, home string) string {
	if sess.MovedFrom == "" {
		return ""
	}
	if sess.ProviderSessionID != "" {
		id := ""
		if mover, ok := provider.(agent.Mover); ok {
			id, _ = mover.MoveConversation(context.Background(), home, sess.ProviderSessionID, sess.ProjectPath)
		}
		if id != sess.ProviderSessionID {
			_ = r.store.SetProviderSessionID(sess.ID, id)
			sess.ProviderSessionID = id
		}
	}
	return "<moved>\nThis task moved to another folder. You now work in " + sess.ProjectPath +
		", not in " + sess.MovedFrom + ". It is another checkout of the same repository: read and change files here, " +
		"even where the conversation so far names the old folder. Files you changed there stayed there.\n</moved>\n\n"
}

// offerWorktree notices that a turn made a worktree, so the task can be
// offered to move there. Only one new folder that the turn itself named
// counts: another task or a terminal may have made one meanwhile.
func (r *Runner) offerWorktree(sess *store.Session, turnID int64, before []string) {
	if sess.ParentID != "" {
		return
	}
	made := ""
	for _, path := range worktrees.Linked(sess.ProjectPath) {
		if slices.Contains(before, path) {
			continue
		}
		if made != "" {
			return
		}
		made = path
	}
	if made == "" {
		return
	}
	// A project of its own is not somewhere a task can move.
	if p, err := r.store.ProjectByPath(made); err == nil && p.ParentProjectID == 0 {
		return
	}
	messages, err := r.store.ListMessages(sess.ID)
	if err != nil {
		return
	}
	if slices.ContainsFunc(messages, func(m store.Message) bool {
		return m.TurnID == turnID && strings.Contains(m.Content, filepath.Base(made))
	}) {
		_ = r.store.SetWorktreeOffer(sess.ID, made)
	}
}
