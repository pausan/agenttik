package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

type switchResult struct {
	Message string `json:"message,omitempty"`
	// Conflicts lists the files the local changes conflict in. The checkout is
	// back where it was; asking again with resolve lets the model merge them.
	Conflicts []string `json:"conflicts,omitempty"`
}

func sendSwitch(c *fiber.Ctx, result switchResult) error {
	if result.Message == "" && len(result.Conflicts) == 0 {
		return c.SendStatus(fiber.StatusNoContent)
	}
	return c.JSON(result)
}

// checkoutPlace is where a switch started: the way back when it fails.
type checkoutPlace struct {
	root, branch, head string // branch is empty on a detached HEAD
	target, targetTip  string // targetTip is empty when the switch creates target
}

func currentPlace(root, target string) (checkoutPlace, error) {
	head, err := runGit(root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return checkoutPlace{}, err
	}
	branch, _ := runGit(root, "symbolic-ref", "--quiet", "--short", "HEAD")
	tip, _ := runGit(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+target)
	return checkoutPlace{root, strings.TrimSpace(branch), strings.TrimSpace(head), target, strings.TrimSpace(tip)}, nil
}

// name is what messages call the place.
func (p checkoutPlace) name() string {
	if p.branch == "" {
		return p.head[:8]
	}
	return p.branch
}

// restore returns to the starting commit, and undoes a target branch that was
// created or fast-forwarded on the way. It never overwrites local changes.
func (p checkoutPlace) restore() error {
	now, err := currentPlace(p.root, p.target)
	if err != nil {
		return err
	}
	if now.branch != p.branch || p.branch == "" && now.head != p.head {
		args := []string{"switch", "--no-guess", "--", p.branch}
		if p.branch == "" {
			args = []string{"switch", "--detach", "--", p.head}
		}
		if _, err := runGit(p.root, args...); err != nil {
			return err
		}
	}
	if now.targetTip == p.targetTip {
		return nil
	}
	switch {
	case p.targetTip == "":
		_, err = runGit(p.root, "branch", "-D", "--", p.target)
	case p.branch == p.target:
		_, err = runGit(p.root, "reset", "--keep", p.head)
	default:
		_, err = runGit(p.root, "update-ref", "refs/heads/"+p.target, p.targetTip, now.targetTip)
	}
	return err
}

// carryChanges runs move, which switches to branch, and takes uncommitted
// changes along. Git does that alone while the edited files are the same on
// both sides. Otherwise the changes are stashed and restored on the new branch.
// If they conflict there, everything is put back and the files are reported,
// unless resolve asks the model to merge them. arriving lists the refs whose
// files the switch may write.
func (s *Server) carryChanges(root, branch string, arriving []string, resolve bool, move func() error) (switchResult, error) {
	var none switchResult
	place, err := currentPlace(root, branch)
	if err != nil {
		// Nothing is committed yet, so there is nothing to stash onto.
		return none, move()
	}
	moveErr := move()
	if moveErr == nil {
		return none, nil
	}
	if status, err := runGit(root, "status", "--porcelain=v1", "--untracked-files=all"); err != nil || status == "" {
		return none, moveErr
	}
	// A remote switch can fail after its first step.
	if err := place.restore(); err != nil {
		return none, fmt.Errorf("%w; return to %s: %w", moveErr, place.name(), err)
	}
	_, stagedErr := runGit(root, "diff", "--cached", "--quiet")
	// Git cannot merge an untracked file with one the branch has. Staged, the
	// two are an ordinary conflict.
	untracked, err := untrackedArriving(root, arriving)
	if err != nil {
		return none, err
	}
	unstage := func() error {
		if len(untracked) == 0 {
			return nil
		}
		_, err := runGit(root, append([]string{"--literal-pathspecs", "reset", "-q", "--"}, untracked...)...)
		return err
	}
	if len(untracked) > 0 {
		if _, err := runGit(root, append([]string{"--literal-pathspecs", "add", "--"}, untracked...)...); err != nil {
			return none, err
		}
	}
	oid, err := stashChanges(root, "agenttik: switching from "+place.name()+" to "+branch)
	if err != nil || oid == "" {
		if err := unstage(); err != nil {
			return none, err
		}
		if err != nil {
			return none, fmt.Errorf("%w; stash local changes: %w", moveErr, err)
		}
		return none, moveErr
	}
	undo := func() error {
		err := discardRestored(root, oid)
		if err == nil {
			err = place.restore()
		}
		if err == nil {
			_, err = runGit(root, "stash", "apply", "--index", oid)
		}
		if err != nil {
			return fmt.Errorf("return to %s: %w; changes remain saved in stash %s", place.name(), err, oid)
		}
		if err := unstage(); err != nil {
			return err
		}
		return dropStash(root, oid)
	}
	fail := func(cause error) (switchResult, error) {
		if err := undo(); err != nil {
			return none, fmt.Errorf("%w; %w", cause, err)
		}
		return none, cause
	}

	if err := move(); err != nil {
		return fail(err)
	}
	message := "Switched to " + branch + ". Local changes were stashed and restored."
	if _, err := runGit(root, "stash", "apply", "--index", oid); err == nil {
		if err := unstage(); err != nil {
			return none, err
		}
		return switchResult{Message: message}, dropStash(root, oid)
	}
	// Restoring the staging split is stricter than restoring the files. Start
	// over without it, so what is left are real conflicts.
	if err := discardRestored(root, oid); err != nil {
		return fail(err)
	}
	if _, err := runGit(root, "stash", "apply", oid); err != nil {
		conflicts, listErr := unmergedFiles(root)
		if listErr != nil || len(conflicts) == 0 {
			return fail(fmt.Errorf("restore local changes: %w", err))
		}
		if !resolve {
			return switchResult{Conflicts: conflicts}, undo()
		}
		// Older Git versions leave untracked files out after a conflict.
		untracked, err := stashedUntracked(root, oid)
		if err != nil {
			return fail(err)
		}
		for _, path := range untracked {
			if _, err := os.Lstat(filepath.Join(root, path)); err != nil {
				return fail(fmt.Errorf("restore untracked file: %w", err))
			}
		}
		before, err := switchState(root, oid, conflicts)
		if err != nil {
			return fail(err)
		}
		if err := s.resolveRestored(root, conflicts); err != nil {
			err = fmt.Errorf("solve conflicts: %w", err)
			// Going back discards edits. Do not discard someone else's.
			if after, stateErr := switchState(root, oid, conflicts); stateErr != nil || after != before {
				return none, fmt.Errorf("%w; other files changed meanwhile, so nothing was undone; changes remain saved in stash %s", err, oid)
			}
			return fail(err)
		}
		// The stash is the only copy of what the user wrote, so it stays.
		message = fmt.Sprintf("Switched to %s. AI solved conflicts in %s. Your original changes are kept in stash %s.",
			branch, strings.Join(conflicts, ", "), oid[:8])
	} else if err := dropStash(root, oid); err != nil {
		return none, err
	}
	if _, err := runGit(root, "reset", "-q"); err != nil {
		return none, err
	}
	if stagedErr != nil {
		message += " Staged changes are now unstaged."
	}
	return switchResult{Message: message}, nil
}

// resolveRestored lets the model merge the conflicted files and checks that no
// conflict is left.
func (s *Server) resolveRestored(root string, paths []string) error {
	choice, err := s.actionModel("merge")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := s.runner.ResolveConflicts(ctx, choice, root, paths); err != nil {
		return err
	}
	if _, err := runGit(root, append([]string{"--literal-pathspecs", "add", "--"}, paths...)...); err != nil {
		return err
	}
	if left, err := unmergedFiles(root); err != nil || len(left) > 0 {
		return fmt.Errorf("unresolved files remain: %s", strings.Join(left, ", "))
	}
	// These are unfinished edits: look for conflict markers, not for spaces.
	args := []string{"--literal-pathspecs", "-c", "core.whitespace=-blank-at-eol,-blank-at-eof,-space-before-tab",
		"diff", "--cached", "--check", "--"}
	if out, err := runGit(root, append(args, paths...)...); err != nil {
		return fmt.Errorf("check conflict resolution: %s %w", out, err)
	}
	return nil
}

// switchState identifies everything that going back would discard, except the
// conflicted files.
func switchState(root, oid string, conflicts []string) (string, error) {
	place, err := currentPlace(root, "")
	if err != nil {
		return "", err
	}
	diff, err := outsideDiff(root, conflicts)
	if err != nil {
		return "", err
	}
	untracked, err := stashedUntracked(root, oid)
	if err != nil {
		return "", err
	}
	var state strings.Builder
	fmt.Fprintf(&state, "%s\x00%s\x00%s", place.branch, place.head, diff)
	for _, path := range untracked {
		if info, err := os.Lstat(filepath.Join(root, path)); err == nil {
			fmt.Fprintf(&state, "\x00%s %d %d", path, info.Size(), info.ModTime().UnixNano())
		}
	}
	return state.String(), nil
}

// discardRestored removes what applying the stash left in the checkout. Only
// the stash's own untracked files go: others were never part of it.
func discardRestored(root, oid string) error {
	untracked, err := stashedUntracked(root, oid)
	if err != nil {
		return err
	}
	// Root keeps a path from leaving the checkout through a symlink.
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	for _, path := range untracked {
		// What is absent or in the way of a tracked file is not the stash's.
		_ = dir.Remove(path)
	}
	_, err = runGit(root, "reset", "--hard", "-q")
	return err
}

func unmergedFiles(root string) ([]string, error) {
	out, err := runGit(root, "diff", "--name-only", "--diff-filter=U", "-z")
	return splitNul(out), err
}

// stashedUntracked lists the untracked files in a stash: its third parent.
func stashedUntracked(root, oid string) ([]string, error) {
	if _, err := runGit(root, "rev-parse", "--verify", "--quiet", oid+"^3"); err != nil {
		return nil, nil
	}
	out, err := runGit(root, "ls-tree", "-r", "--full-tree", "--name-only", "-z", oid+"^3")
	return splitNul(out), err
}

// untrackedArriving lists the untracked files that also exist in one of refs.
func untrackedArriving(root string, refs []string) ([]string, error) {
	out, err := runGit(root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil || out == "" {
		return nil, err
	}
	arriving := map[string]bool{}
	for _, ref := range refs {
		tree, err := runGit(root, "ls-tree", "-r", "--full-tree", "--name-only", "-z", ref)
		if err != nil {
			return nil, err
		}
		for _, path := range splitNul(tree) {
			arriving[path] = true
		}
	}
	var found []string
	for _, path := range splitNul(out) {
		if arriving[path] {
			found = append(found, path)
		}
	}
	return found, nil
}

func splitNul(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

// stashChanges stashes changed and untracked files and answers with the stash
// commit, or with nothing when Git found nothing it can stash.
func stashChanges(root, message string) (string, error) {
	before, _ := runGit(root, "rev-parse", "--verify", "--quiet", "refs/stash")
	if _, err := runGit(root, "stash", "push", "--include-untracked", "-m", message); err != nil {
		return "", err
	}
	after, err := runGit(root, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil || after == before {
		return "", nil
	}
	return strings.TrimSpace(after), nil
}

func dropStash(root, oid string) error {
	stashes, err := runGit(root, "stash", "list", "--format=%H %gd")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(stashes, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == oid {
			_, err = runGit(root, "stash", "drop", fields[1])
			return err
		}
	}
	return nil
}
