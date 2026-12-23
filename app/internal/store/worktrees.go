package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// A worktree in use is a project whose parent_project_id names the project it
// is another checkout of. It owns its tasks, schedules, queue and folder; the
// standing options are the parent's. See specs/104-worktrees.md.

// projectFamily is a project and its worktrees, named by the first parameter.
// A worktree has none of its own, so for one it is just itself.
const projectFamily = `SELECT id FROM projects WHERE id = ?1 OR parent_project_id = ?1`

// optionsOwner is the project whose prompt, mode and run mode p follows.
const optionsOwner = `CASE p.parent_project_id WHEN 0 THEN p.id ELSE p.parent_project_id END`

// optionsOf is the same for a project named by a parameter.
const optionsOf = `(SELECT ` + optionsOwner + ` FROM projects p WHERE p.id = ?)`

// openWorktrees is every worktree in use, by parent. An archived project's
// are archived with it.
func (s *Store) openWorktrees() (map[int64][]Project, error) {
	rows, err := s.db.Query(`SELECT id, name, path, created_at, position, queue_paused, parent_project_id
		FROM projects WHERE parent_project_id <> 0 AND archived_at = 0 ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}
	defer rows.Close()
	out := map[int64][]Project{}
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Path, &p.CreatedAt, &p.Position, &p.QueuePaused, &p.ParentProjectID); err != nil {
			return nil, fmt.Errorf("list worktrees: %w", err)
		}
		out[p.ParentProjectID] = append(out[p.ParentProjectID], p)
	}
	return out, rows.Err()
}

// ProjectByPath finds the project or worktree on a folder.
func (s *Store) ProjectByPath(path string) (*Project, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM projects WHERE path = ?`, path).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("project at %s: %w", path, err)
	}
	return s.GetProject(id)
}

// FamilyIDs names a project and every worktree opened under it, itself first.
func (s *Store) FamilyIDs(id int64) ([]int64, error) {
	rows, err := s.db.Query(projectFamily+` ORDER BY parent_project_id, id`, id)
	if err != nil {
		return nil, fmt.Errorf("worktrees of project %d: %w", id, err)
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var member int64
		if err := rows.Scan(&member); err != nil {
			return nil, err
		}
		ids = append(ids, member)
	}
	return ids, rows.Err()
}

// OpenWorktree gives a folder a place under a project, or returns the one it
// has. A folder that is a project in its own right is ErrPathInUse.
func (s *Store) OpenWorktree(parentID int64, name, path string) (*Project, error) {
	parent, err := s.GetProject(parentID)
	if err != nil {
		return nil, err
	}
	if parent.ParentProjectID != 0 {
		return nil, fmt.Errorf("project %d is a worktree itself", parentID)
	}
	res, err := s.db.Exec(`INSERT INTO projects (name, path, created_at, parent_project_id) VALUES (?, ?, ?, ?)`,
		name, path, nowMillis(), parentID)
	if pathTaken(err) {
		existing, err := s.ProjectByPath(path)
		if err == nil && existing.ParentProjectID != parentID {
			err = ErrPathInUse
		}
		return existing, err
	}
	if err != nil {
		return nil, fmt.Errorf("open worktree: %w", err)
	}
	id, _ := res.LastInsertId()
	return s.GetProject(id)
}

// promoteWorktree answers adding a folder that is already open as a worktree:
// it becomes a project in its own right and keeps its tasks. The options it
// was following come along as its own.
func (s *Store) promoteWorktree(name, path string) (*Project, error) {
	p, err := s.ProjectByPath(path)
	if err != nil {
		return nil, err
	}
	if p.ParentProjectID == 0 {
		return nil, ErrPathInUse
	}
	_, err = s.db.Exec(`UPDATE projects SET parent_project_id = 0, name = ?, prompt = ?, mode_id = ?, run_mode = ?,
		worktree_setup = ?, archived_at = 0,
		position = (SELECT CASE (SELECT new_item_position FROM general_config WHERE id = 1)
		      WHEN 'bottom' THEN COALESCE(MAX(position), 0) + 1
		      ELSE COALESCE(MIN(position), 0) - 1 END FROM projects)
		WHERE id = ?`, name, p.Prompt, p.ModeID, p.RunMode, p.WorktreeSetup, p.ID)
	if err != nil {
		return nil, fmt.Errorf("promote worktree %d: %w", p.ID, err)
	}
	return s.GetProject(p.ID)
}

// CloseWorktree drops a worktree whose folder is gone. What it finished stays
// readable under its project, and can be picked up from there.
func (s *Store) CloseWorktree(id int64) error {
	p, err := s.GetProject(id)
	if err != nil {
		return err
	}
	if p.ParentProjectID == 0 {
		return fmt.Errorf("project %d is not a worktree", id)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(moveSessions+` WHERE project_id = ?`,
		p.ParentProjectID, p.ParentProjectID, p.Path, id); err != nil {
		return fmt.Errorf("close worktree %d: %w", id, err)
	}
	if _, err := tx.Exec(`UPDATE schedules SET project_id = ? WHERE project_id = ?`, p.ParentProjectID, id); err != nil {
		return fmt.Errorf("close worktree %d: %w", id, err)
	}
	if _, err := tx.Exec(`DELETE FROM projects WHERE id = ?`, id); err != nil {
		return fmt.Errorf("close worktree %d: %w", id, err)
	}
	return tx.Commit()
}

// moveSessions takes the new project twice and the folder being left. A task
// that moves again before running keeps the folder its provider really knows;
// one that moves back to it, or never ran, has nothing to remember.
const moveSessions = `UPDATE sessions SET project_id = ?, worktree_offer = '', moved_from = CASE
	WHEN moved_from = (SELECT path FROM projects WHERE id = ?) THEN ''
	WHEN moved_from <> '' THEN moved_from
	WHEN EXISTS (SELECT 1 FROM turns t WHERE t.session_id = sessions.id) THEN ?
	ELSE '' END`

// MoveSession puts a task, and the threads drawn in it, under another
// worktree of the same project. The caller keeps its turns from starting.
func (s *Store) MoveSession(id string, projectID int64) error {
	sess, err := s.GetSession(id)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Read before the move: the task must not count itself.
	var position int64
	if err := tx.QueryRow(`SELECT CASE (SELECT new_item_position FROM general_config WHERE id = 1)
		WHEN 'bottom' THEN COALESCE(MAX(position), 0) + 1 ELSE COALESCE(MIN(position), 0) - 1 END
		FROM sessions WHERE project_id = ?`, projectID).Scan(&position); err != nil {
		return fmt.Errorf("move session %s: %w", id, err)
	}
	if _, err := tx.Exec(moveSessions+` WHERE id = ? OR parent_id = ?`,
		projectID, projectID, sess.ProjectPath, id, id); err != nil {
		return fmt.Errorf("move session %s: %w", id, err)
	}
	if _, err := tx.Exec(`UPDATE sessions SET position = ? WHERE id = ?`, position, id); err != nil {
		return fmt.Errorf("move session %s: %w", id, err)
	}
	return tx.Commit()
}

// SetSessionMoved records that the provider's conversation caught up with the
// task's folder, under the id it now goes by.
func (s *Store) SetSessionMoved(id, providerSessionID string) error {
	_, err := s.db.Exec(`UPDATE sessions SET moved_from = '', provider_session_id = ? WHERE id = ?`, providerSessionID, id)
	if err != nil {
		return fmt.Errorf("session %s moved: %w", id, err)
	}
	return nil
}

// SetWorktreeOffer remembers a worktree the task made, for the offer to move
// there; empty takes the offer back.
func (s *Store) SetWorktreeOffer(id, path string) error {
	_, err := s.db.Exec(`UPDATE sessions SET worktree_offer = ? WHERE id = ?`, path, id)
	if err != nil {
		return fmt.Errorf("worktree offer on session %s: %w", id, err)
	}
	return nil
}

// SetWorktreeSetup saves the command run once in every new worktree.
func (s *Store) SetWorktreeSetup(id int64, command string) error {
	_, err := s.db.Exec(`UPDATE projects SET worktree_setup = ? WHERE id = `+optionsOf, command, id)
	if err != nil {
		return fmt.Errorf("worktree setup of project %d: %w", id, err)
	}
	return nil
}

// HasOpenTasks reports whether a project or worktree has tasks or jobs that
// are not archived.
func (s *Store) HasOpenTasks(id int64) (bool, error) {
	var open bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions WHERE project_id = ?1 AND done_at = 0 AND parent_id = '')
		OR EXISTS (SELECT 1 FROM schedules WHERE project_id = ?1 AND done_at = 0)`, id).Scan(&open)
	return open, err
}
