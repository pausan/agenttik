// Package worktrees reads a repository's linked worktrees and checked out
// branches straight from its files. The sidebar and every turn ask, and
// starting git for each would cost more than the answer. See
// specs/104-worktrees.md.
package worktrees

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// GitDir is the folder holding root's HEAD and index: root/.git, or the entry
// a linked worktree's .git file points at. Empty when root is not the top of
// a checkout.
func GitDir(root string) string {
	path := filepath.Join(root, ".git")
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return path
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return ""
	}
	return absolute(target, root)
}

// commonDir is what every worktree of a repository shares.
func commonDir(gitDir string) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	return absolute(strings.TrimSpace(string(data)), gitDir)
}

func absolute(path, base string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	return filepath.Clean(path)
}

// Branch is the branch checked out in root, the short commit when none is, or
// empty when root is not the top of a checkout.
func Branch(root string) string {
	dir := GitDir(root)
	if dir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(data))
	if ref, ok := strings.CutPrefix(head, "ref: "); ok {
		return strings.TrimPrefix(ref, "refs/heads/")
	}
	return head[:min(len(head), 7)]
}

// Same reports whether two folders are checkouts of one repository.
func Same(a, b string) bool {
	dirA, dirB := GitDir(a), GitDir(b)
	return dirA != "" && dirB != "" && commonDir(dirA) == commonDir(dirB)
}

// Others lists the folders of root's repository besides root itself: its main
// checkout and what Linked answers.
func Others(root string) []string {
	dir := GitDir(root)
	if dir == "" {
		return nil
	}
	all := Linked(root)
	if common := commonDir(dir); common != dir && filepath.Base(common) == ".git" {
		all = append([]string{filepath.Dir(common)}, all...)
	}
	return slices.DeleteFunc(all, func(path string) bool { return GitDir(path) == dir })
}

// Linked lists the folders of the linked worktrees of root's repository that
// still exist. One that is locked is left out: whoever locked it, such as an
// agent giving a subagent a folder, is not done with it.
func Linked(root string) []string {
	dir := GitDir(root)
	if dir == "" {
		return nil
	}
	admin := filepath.Join(commonDir(dir), "worktrees")
	entries, err := os.ReadDir(admin)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(admin, entry.Name(), "gitdir"))
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(admin, entry.Name(), "locked")); err == nil {
			continue
		}
		dotGit := absolute(strings.TrimSpace(string(data)), filepath.Join(admin, entry.Name()))
		if _, err := os.Stat(dotGit); err == nil {
			out = append(out, filepath.Dir(dotGit))
		}
	}
	return out
}
