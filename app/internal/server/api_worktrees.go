package server

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/pausan/agenttik/app/internal/store"
)

// worktree is one folder of a project's repository. See
// specs/104-worktrees.md.
type worktree struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Branch string `json:"branch"` // the short commit when no branch is checked out
	Head   string `json:"head"`

	// ProjectID is set once the worktree was opened. Own marks the project's
	// own folder, and External a folder that is a separate project.
	ProjectID int64 `json:"project_id,omitempty"`
	Own       bool  `json:"own,omitempty"`
	External  bool  `json:"external,omitempty"`

	// Main is the checkout git will not remove, Missing one whose folder is
	// gone.
	Main    bool `json:"main,omitempty"`
	Missing bool `json:"missing,omitempty"`

	// Only the opened ones are measured: Changed files, and commits Ahead and
	// Behind of the project's own folder.
	Changed int `json:"changed"`
	Ahead   int `json:"ahead"`
	Behind  int `json:"behind"`
}

// worktreeProject finds the project whose worktrees a request is about, and
// its folder. Asked of a worktree, that is the project it belongs to.
func (s *Server) worktreeProject(c *fiber.Ctx) (*store.Project, string, error) {
	id, err := projectID(c)
	if err != nil {
		return nil, "", err
	}
	p, err := s.store.GetProject(id)
	if err == nil && p.ParentProjectID != 0 {
		p, err = s.store.GetProject(p.ParentProjectID)
	}
	if err != nil {
		return nil, "", err
	}
	root, err := filepath.EvalSymlinks(p.Path)
	if err != nil {
		return nil, "", badRequest("project folder unavailable: %v", err)
	}
	return p, root, nil
}

// worktreesOf lists the repository's folders, git's main one first. A project
// that only holds repositories in its subfolders has none.
func (s *Server) worktreesOf(p *store.Project, root string) ([]worktree, error) {
	list := []worktree{}
	if !isGitRepo(root) {
		return list, nil
	}
	out, err := runGit(root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, badRequest("%s", err)
	}
	for i, block := range strings.Split(strings.TrimSpace(out), "\n\n") {
		w := worktree{Main: i == 0}
		bare := false
		for _, line := range strings.Split(block, "\n") {
			key, value, _ := strings.Cut(line, " ")
			switch key {
			case "worktree":
				w.Path = filepath.FromSlash(value)
			case "HEAD":
				w.Head = value
			case "branch":
				w.Branch = strings.TrimPrefix(value, "refs/heads/")
			case "bare":
				bare = true
			}
		}
		if bare || w.Path == "" {
			continue
		}
		if w.Branch == "" {
			w.Branch = w.Head[:min(len(w.Head), 7)]
		}
		w.Name = filepath.Base(w.Path)
		real, err := filepath.EvalSymlinks(w.Path)
		w.Missing = err != nil
		if real == root {
			w.Own, w.ProjectID = true, p.ID
		} else if known, err := s.store.ProjectByPath(w.Path); err == nil {
			w.ProjectID, w.External = known.ID, known.ParentProjectID != p.ID
		}
		list = append(list, w)
	}
	return list, nil
}

func (s *Server) listWorktrees(c *fiber.Ctx) error {
	p, root, err := s.worktreeProject(c)
	if err != nil {
		return err
	}
	list, err := s.worktreesOf(p, root)
	if err != nil {
		return err
	}
	if len(list) < 2 {
		return c.JSON(list)
	}
	own := ""
	for _, w := range list {
		if w.Own {
			own = w.Head
		}
	}
	// Reading a large checkout's status takes a while and a core, so a few at
	// a time.
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range list {
		w := &list[i]
		if w.ProjectID == 0 || w.External || w.Missing {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			w.Changed, _ = changedFiles(w.Path)
			if out, err := runGit(root, "rev-list", "--left-right", "--count", own+"..."+w.Head); err == nil {
				if counts := strings.Fields(out); len(counts) == 2 {
					w.Behind, _ = strconv.Atoi(counts[0])
					w.Ahead, _ = strconv.Atoi(counts[1])
				}
			}
		}()
	}
	wg.Wait()
	return c.JSON(list)
}

func changedFiles(root string) (int, error) {
	out, err := runGit(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	return len(parseStatus(out)), err
}

// openWorktree gives a worktree a place in the project, so its files can be
// read and tasks can work in it. With a branch it makes the worktree first,
// and types the setup command into a terminal there.
func (s *Server) openWorktree(c *fiber.Ctx) error {
	p, root, err := s.worktreeProject(c)
	if err != nil {
		return err
	}
	var body struct {
		Path   string  `json:"path"`
		Branch string  `json:"branch"`
		From   string  `json:"from"`
		Folder string  `json:"folder"`
		Setup  *string `json:"setup"`
		terminalSize
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if body.Branch != "" {
		if body.Path, err = s.addWorktree(root, body.Branch, body.From, body.Folder); err != nil {
			return err
		}
	}
	list, err := s.worktreesOf(p, root)
	if err != nil {
		return err
	}
	var found *worktree
	for i := range list {
		if list[i].Path == body.Path {
			found = &list[i]
		}
	}
	if found == nil || found.Missing {
		return badRequest("%s is not a worktree of this project", body.Path)
	}
	if found.ProjectID == 0 {
		opened, err := s.store.OpenWorktree(p.ID, found.Name, found.Path)
		if err != nil {
			return err
		}
		found.ProjectID = opened.ID
	} else if found.External {
		if known, err := s.store.GetProject(found.ProjectID); err != nil {
			return err
		} else if known.ArchivedAt != 0 || known.HiddenAt != 0 {
			return fiber.NewError(fiber.StatusConflict, "this folder is the project "+known.Name+", which is archived or hidden; restore it first")
		}
	}
	answer := fiber.Map{"project_id": found.ProjectID, "path": found.Path, "branch": found.Branch}
	if body.Branch != "" && body.Setup != nil {
		setup := strings.TrimSpace(*body.Setup)
		if err := s.store.SetWorktreeSetup(p.ID, setup); err != nil {
			return err
		}
		if setup != "" {
			// In a terminal rather than out of sight: it can take minutes, ask
			// something or fail, and the user should see any of that.
			info, err := s.terminals.Open(found.ProjectID, found.Path, body.Cols, body.Rows)
			if err == nil {
				err = s.terminals.Write(info.ID, []byte(setup+"\r"))
			}
			if err != nil {
				answer["warning"] = "The worktree is ready, but its setup command did not start: " + err.Error()
			} else {
				answer["terminal"] = info.ID
			}
		}
	}
	s.projectsChanged()
	return c.JSON(answer)
}

func (s *Server) addWorktree(root, branch, from, folder string) (string, error) {
	if _, err := runGit(root, "check-ref-format", "refs/heads/"+branch); err != nil || strings.HasPrefix(branch, "-") {
		return "", badRequest("invalid branch")
	}
	if from == "" {
		from = "HEAD"
	}
	if strings.HasPrefix(from, "-") {
		return "", badRequest("invalid start")
	}
	if folder = strings.TrimSpace(folder); folder == "" {
		return "", badRequest("folder is required")
	}
	if folder = expandHome(folder); !filepath.IsAbs(folder) {
		folder = filepath.Join(filepath.Dir(root), folder)
	}
	if entries, err := os.ReadDir(folder); err == nil && len(entries) > 0 || err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", badRequest("%s already exists", folder)
	}
	unlock, err := s.lockRepository(root)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Without --no-track a branch started from origin/main would pull from and
	// push to main.
	if _, err := runGitWithTimeout(root, 2*time.Minute, "worktree", "add", "--no-track", "-b", branch, "--", folder, from); err != nil {
		return "", badRequest("%s", err)
	}
	// As git lists it.
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", err
	}
	return real, nil
}

// removeWorktree deletes a worktree's folder. Its branch stays. Files that
// were never committed are only lost once the user has been told how many.
func (s *Server) removeWorktree(c *fiber.Ctx) error {
	p, root, err := s.worktreeProject(c)
	if err != nil {
		return err
	}
	var body struct {
		Path  string `json:"path"`
		Force bool   `json:"force"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	list, err := s.worktreesOf(p, root)
	if err != nil {
		return err
	}
	var found *worktree
	for i := range list {
		if list[i].Path == body.Path {
			found = &list[i]
		}
	}
	switch {
	case found == nil:
		return badRequest("%s is not a worktree of this project", body.Path)
	case found.Own || found.Main:
		return badRequest("the project folder cannot be removed")
	case found.External:
		return badRequest("this folder is a project of its own")
	}
	if !body.Force && !found.Missing {
		changed, err := changedFiles(found.Path)
		if err != nil {
			return badRequest("%s", err)
		}
		if changed > 0 {
			return c.JSON(fiber.Map{"confirmForce": true, "changed": changed})
		}
	}
	unlock, err := s.lockRepository(root)
	if err != nil {
		return err
	}
	defer unlock()
	remove := func() error {
		if found.ProjectID != 0 {
			if open, err := s.store.HasOpenTasks(found.ProjectID); err != nil {
				return err
			} else if open {
				return fiber.NewError(fiber.StatusConflict, "archive or move this worktree's tasks and jobs first")
			}
			s.terminals.CloseProject(found.ProjectID)
		}
		args := []string{"worktree", "remove"}
		if body.Force {
			args = append(args, "--force")
		}
		if _, err := runGitWithTimeout(root, 2*time.Minute, append(args, "--", found.Path)...); err != nil {
			return badRequest("%s", err)
		}
		if found.ProjectID != 0 {
			return s.store.CloseWorktree(found.ProjectID)
		}
		return nil
	}
	if found.ProjectID == 0 {
		err = remove()
	} else {
		err = s.runner.WithIdleProject(found.ProjectID, remove)
	}
	if err != nil {
		return err
	}
	s.projectsChanged()
	return c.JSON(fiber.Map{"removed": true})
}

// moveTask puts a task under this worktree, or back under the project.
func (s *Server) moveTask(c *fiber.Ctx) error {
	id, err := projectID(c)
	if err != nil {
		return err
	}
	var body struct {
		SessionID string `json:"session_id"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if err := s.runner.MoveTask(body.SessionID, id); err != nil {
		return err
	}
	session, err := s.store.GetSession(body.SessionID)
	if err != nil {
		return err
	}
	s.sessionChanged(session.ID, session)
	s.projectsChanged()
	return c.JSON(session)
}
