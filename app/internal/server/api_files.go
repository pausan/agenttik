package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/pausan/agenttik/app/internal/process"
)

const (
	// maxTreeEntries bounds one tree listing: files, ignored files and empty
	// folders together. Projects stay well inside it — the largest one here
	// holds 159,768, nearly all of them ignored dependencies. It is for the
	// folder that is not a project: a home directory is 9.6 million files, a
	// 1 GB answer the server built in memory and the window never finished
	// parsing.
	maxTreeEntries = 200_000
	maxFileBytes   = 2 << 20 // 2 MiB
	gitTimeout     = 5 * time.Second
)

// skipDirs are excluded from repository discovery and filesystem watching.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, ".venv": true,
	"vendor": true, "__pycache__": true,
}

func (s *Server) projectRoot(c *fiber.Ctx) (string, error) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return "", badRequest("invalid project id")
	}
	p, err := s.store.GetProject(id)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(p.Path)
	if err != nil {
		return "", badRequest("project folder unavailable: %v", err)
	}
	return root, nil
}

// resolveInRoot maps a client-supplied relative path to an absolute one and
// refuses anything that escapes the project folder.
func resolveInRoot(root, rel string) (string, error) {
	if rel == "" {
		return "", badRequest("path is required")
	}
	if filepath.IsAbs(rel) {
		return "", badRequest("path must be relative to the project")
	}
	clean := filepath.Clean(rel)
	// Reject traversal rather than silently clamping it to the root, so the
	// caller gets a clear error instead of a puzzling "no such file".
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", badRequest("path escapes the project folder")
	}
	abs := filepath.Join(root, clean)
	// Follow symlinks before checking, so a link pointing outside is caught.
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	if abs != root && !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
		return "", badRequest("path escapes the project folder")
	}
	return abs, nil
}

// A path the client gives absolute names a file it found outside the project:
// a transcript link into another checkout, a log under /tmp. Reading one is
// allowed. Writing is not — saving, and the three entry edits, keep taking
// the path relative and so keep the project boundary.
func resolveReadableFile(root, path string) (string, error) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	return resolveInRoot(root, path)
}

// previewFilePath resolves what the preview and its metadata read, and says
// which root to read it against. A working copy may sit outside the project,
// so root is then only the project the tab was opened from. A revision cannot:
// git answers for the files of one repository, which is the root to find it in.
func (s *Server) previewFilePath(c *fiber.Ctx) (root, rel, abs string, err error) {
	if path := c.Query("path"); filepath.IsAbs(path) && c.Query("rev") == "" {
		if root, err = s.projectRoot(c); err != nil {
			return "", "", "", err
		}
		abs, err = resolveReadableFile(root, path)
		return root, path, abs, err
	}
	if root, err = s.repositoryRoot(c); err != nil {
		return "", "", "", err
	}
	if rel, err = s.repositoryFilePath(c, root); err != nil {
		return "", "", "", err
	}
	abs, err = resolveInRoot(root, rel)
	return root, rel, abs, err
}

type fileEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size,omitempty"`
}

// projectFiles is the tree listing: what git tracks or would track, and what
// it ignores, kept apart rather than mixed. The pane needs to know which is
// which — ignored files are drawn grey and their folders start shut — and the
// order matters here too. See listFiles.
//
// Dirs carries the folders holding no listed file. A tree built from file
// paths cannot imply those, and a folder just created from the Tree is
// exactly one of them. See emptyDirs.
//
// Truncated says the folder holds more than one listing carries, and this is
// only the first part of it. See listTree.
//
// Version names this exact listing. A client that already holds it sends it
// back as `since`, and gets `{version, unchanged: true}` instead of the lists.
type projectFiles struct {
	Files     []string `json:"files"`
	Ignored   []string `json:"ignored"`
	Dirs      []string `json:"dirs"`
	Truncated bool     `json:"truncated,omitempty"`
	Version   string   `json:"version"`
}

// projectTree answers the Tree. Most re-reads follow a file being saved, which
// leaves the listing as it was; with dependency folders in it that listing can
// be 15 MB of JSON, so an unchanged one is not sent again.
func (s *Server) projectTree(c *fiber.Ctx) error {
	root, err := s.projectRoot(c)
	if err != nil {
		return err
	}
	tree := listTree(root, maxTreeEntries)
	if since := c.Query("since"); since != "" && since == tree.Version {
		return c.JSON(fiber.Map{"version": tree.Version, "unchanged": true})
	}
	return c.JSON(tree)
}

// listTree fills one listing of at most max entries. The project's own files
// come first, the ignored ones get what is left and the empty folders the
// rest: a dependency folder can hold a hundred times the project, and must
// never push a real file out. A cut listing names no empty folders, since it
// cannot tell a folder holding nothing from one whose files fell past the cut.
func listTree(root string, max int) projectFiles {
	files, ignored, cut := listFiles(root, max)
	tree := projectFiles{Files: files, Ignored: ignored, Dirs: []string{}, Truncated: cut}
	if !cut {
		tree.Dirs, tree.Truncated = emptyDirs(root, files, ignored, max-len(files)-len(ignored))
	}
	tree.Version = treeVersion(tree)
	return tree
}

// treeVersion hashes a listing. A zero byte ends each path and a one byte each
// list, so moving a path from one list to the next changes the hash.
func treeVersion(t projectFiles) string {
	h := fnv.New64a()
	// One reused buffer: fnv takes bytes, and a copy per path is 200,000 of them.
	var buf []byte
	for _, list := range [][]string{t.Files, t.Ignored, t.Dirs} {
		for _, p := range list {
			buf = append(append(buf[:0], p...), 0)
			h.Write(buf)
		}
		h.Write([]byte{1})
	}
	if t.Truncated {
		h.Write([]byte{2})
	}
	return strconv.FormatUint(h.Sum64(), 36)
}

// listFiles prefers git, which gives us .gitignore handling for free and is
// far faster than walking a large working tree. Outside git, it walks every
// folder except repository metadata. Either way it stops at max entries and
// says whether it had to.
func listFiles(root string, max int) ([]string, []string, bool) {
	if isGitRepo(root) {
		if files, ignored, cut, err := listRepository(root, max); err == nil {
			return files, ignored, cut
		}
	}
	files, cut := walkFiles(root, max)
	sort.Strings(files)
	return files, []string{}, cut
}

// listRepository lists what git tracks, then what it would track, then what
// it ignores, each from what the one before left of max. Asked for the first
// two at once, git prints the untracked files first, so a folder not yet in
// .gitignore would push the project out of its own listing.
func listRepository(root string, max int) ([]string, []string, bool, error) {
	tracked, cut, err := gitList(root, max, "ls-files", "--cached")
	if err != nil {
		return nil, nil, false, err
	}
	files := withoutDeleted(root, tracked)
	if cut {
		return files, []string{}, true, nil
	}
	untracked, cut, err := gitList(root, max-len(files), "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, nil, false, err
	}
	files = append(files, untracked...)
	if cut {
		return files, []string{}, true, nil
	}
	ignored, cut := listIgnored(root, max-len(files))
	return files, ignored, cut, nil
}

// listIgnored lists the files git ignore rules cover, at most max of them.
func listIgnored(root string, max int) ([]string, bool) {
	// --ignored only means anything alongside --exclude-standard: without it
	// git has no set of patterns to call something ignored against.
	ignored, cut, err := gitList(root, max, "ls-files", "--others", "--ignored", "--exclude-standard")
	if err != nil {
		return []string{}, false
	}
	return ignored, cut
}

// walkFiles lists a folder that is not a repository a level at a time, so a
// folder too large to list whole keeps its upper levels: a home directory
// shows its own folders rather than the first files of ~/.cache. It stops at
// max files and says whether it had to.
func walkFiles(root string, max int) ([]string, bool) {
	paths := []string{}
	queue := []string{""}
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		// An unreadable folder is skipped, not fatal; whatever it gave up
		// before failing is still listed.
		entries, _ := os.ReadDir(filepath.Join(root, filepath.FromSlash(rel)))
		for _, e := range entries {
			path := e.Name()
			if rel != "" {
				path = rel + "/" + path
			}
			// A symlink is not an IsDir, so one to a folder is listed rather
			// than followed out of the project.
			if e.IsDir() {
				if e.Name() != ".git" {
					queue = append(queue, path)
				}
				continue
			}
			if len(paths) == max {
				return paths, true
			}
			paths = append(paths, path)
		}
	}
	return paths, false
}

// emptyDirs names the folders no listed file lives in. The tree is built from
// file paths, so a folder holding nothing would otherwise not appear at all —
// and a folder just created from the Tree is exactly that until something is
// written into it.
//
// The walk costs one read per folder the project actually has: it descends
// only where the listing says there is something, so a dependency folder is
// seen once at its own level and never entered. A folder whose contents are
// all ignored is already in the tree through those files and is neither named
// here nor walked, which is what keeps `node_modules` out of both.
//
// It goes a level at a time, like walkFiles, names at most max folders and
// says whether there were more.
func emptyDirs(root string, files, ignored []string, max int) ([]string, bool) {
	out := []string{}
	files, ignored = sorted(files), sorted(ignored)
	queue := []string{""}
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue // unreadable is simply a folder we cannot report on
		}
		for _, e := range entries {
			// A symlink is not an IsDir, which is deliberate: following one
			// would leave the project and could loop.
			if !e.IsDir() || e.Name() == ".git" {
				continue
			}
			child := e.Name()
			if rel != "" {
				child = rel + "/" + e.Name()
			}
			if !hasUnder(files, child) {
				if hasUnder(ignored, child) {
					continue
				}
				if len(out) == max {
					return out, true
				}
				out = append(out, child)
			}
			queue = append(queue, child)
		}
	}
	return out, false
}

// hasUnder reports whether any listed path lives inside dir. The lists are in
// byte order, so this is a binary search rather than a set of every ancestor
// of every path — the ignored half alone is 13,789 of them here.
func hasUnder(list []string, dir string) bool {
	prefix := dir + "/"
	i := sort.SearchStrings(list, prefix)
	return i < len(list) && strings.HasPrefix(list[i], prefix)
}

// sorted is what hasUnder needs and what it is nearly always already given:
// git writes its listings in byte order and the hand-walked fallback sorts
// its own. A path git had to quote is the exception, and one of those must
// not quietly turn a dependency folder into an empty one.
func sorted(list []string) []string {
	if sort.StringsAreSorted(list) {
		return list
	}
	out := append([]string(nil), list...)
	sort.Strings(out)
	return out
}

// withoutDeleted drops the tracked files that are no longer on disk. Git keeps
// listing them until the deletion is staged, and a tree that still showed them
// would open tabs on files that are not there. The usual answer is empty, so
// this costs one git call and nothing else.
func withoutDeleted(root string, paths []string) []string {
	out, err := runGit(root, "ls-files", "--deleted")
	if err != nil {
		return paths
	}
	gone := splitLines(out)
	if len(gone) == 0 {
		return paths
	}
	drop := make(map[string]bool, len(gone))
	for _, path := range gone {
		drop[path] = true
	}
	kept := paths[:0]
	for _, path := range paths {
		if !drop[path] {
			kept = append(kept, path)
		}
	}
	return kept
}

type changedFile struct {
	Path     string `json:"path"`
	Status   string `json:"status"`
	Staged   bool   `json:"staged"`
	Unstaged bool   `json:"unstaged"`
	Original string `json:"-"`
}

func (s *Server) projectChanges(c *fiber.Ctx) error {
	root, err := s.repositoryRoot(c)
	if err != nil {
		return err
	}
	if !isGitRepo(root) {
		return c.JSON([]changedFile{})
	}
	out, err := runGit(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return err
	}
	files := parseStatus(out)
	prefix := s.repositoryPrefix(c, root)
	for i := range files {
		files[i].Path = prefix + files[i].Path
	}
	return c.JSON(files)
}

// NUL delimiters preserve filenames containing whitespace, quotes and arrows.
func parseStatus(out string) []changedFile {
	files := []changedFile{}
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		line := entries[i]
		if len(line) < 4 {
			continue
		}
		f := changedFile{Path: line[3:], Status: strings.TrimSpace(line[:2]),
			Staged: line[0] != ' ' && line[0] != '?', Unstaged: line[1] != ' '}
		if strings.ContainsAny(line[:2], "RC") && i+1 < len(entries) {
			i++
			f.Original = entries[i]
		}
		files = append(files, f)
	}
	return files
}

type fileDiff struct {
	Path    string `json:"path"`
	Diff    string `json:"diff"`
	Partial bool   `json:"partial"`
}

// projectDiff is the working-tree diff of one file, for the Diff half of a
// file tab. An untracked file has nothing to diff against HEAD, so it is
// compared with an empty file and reads as entirely new rather than as no
// change at all.
func (s *Server) projectDiff(c *fiber.Ctx) error {
	root, err := s.repositoryRoot(c)
	if err != nil {
		return err
	}
	rel, err := s.repositoryFilePath(c, root)
	if err != nil {
		return err
	}
	if _, err := resolveInRoot(root, rel); err != nil {
		return err
	}
	if !isGitRepo(root) {
		return c.JSON(fileDiff{Path: rel})
	}

	context := diffContext(c)
	side := c.Query("side")
	var out string
	if side == "staged" {
		// HEAD to the index; with no commits yet, the index against nothing.
		out, _ = gitDiff(root, "diff", "--no-color", context, "--cached", "--", rel)
	} else if _, err := runGit(root, "ls-files", "--error-unmatch", "--", rel); err == nil {
		if side == "unstaged" {
			// The index to the working tree: what staging would add.
			out, _ = gitDiff(root, "diff", "--no-color", context, "--", rel)
		} else if out, err = gitDiff(root, "diff", "--no-color", context, "HEAD", "--", rel); err != nil {
			// HEAD covers staged and unstaged together; a repository with no
			// commits has no HEAD, and there the index is the only baseline.
			out, _ = gitDiff(root, "diff", "--no-color", context, "--cached", "--", rel)
		}
	} else {
		out, _ = gitDiff(root, "diff", "--no-color", context, "--no-index", "--", os.DevNull, rel)
	}

	body := fileDiff{Path: rel, Partial: len(out) > maxFileBytes}
	if body.Partial {
		out = out[:maxFileBytes]
	}
	body.Diff = out
	return c.JSON(body)
}

// Whole-file context stays subject to the response and rendering limits.
func diffContext(c *fiber.Ctx) string {
	if c.Query("context") == "full" {
		return "--unified=2147483647"
	}
	return "--unified=3"
}

// gitDiff runs one diff. Diff exits 1 when it finds differences, which is the
// normal case here, so output that git actually produced is never an error.
func gitDiff(root string, args ...string) (string, error) {
	out, err := runGit(root, args...)
	if err != nil && out == "" {
		return "", err
	}
	return out, nil
}

type fileContent struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Content string `json:"content"`
	Binary  bool   `json:"binary"`
	Partial bool   `json:"partial"`
	Hex     string `json:"hex,omitempty"`
	Version string `json:"version,omitempty"`
}

func (s *Server) projectFile(c *fiber.Ctx) error {
	var buf []byte
	var size int64
	var err error
	rel := c.Query("path")
	if c.Query("rev") != "" {
		rel, buf, size, err = s.revisionFile(c)
	} else {
		buf, size, err = s.workingFile(c, rel)
	}
	if err != nil {
		return err
	}
	n := len(buf)
	// A preview cap can split a valid UTF-8 rune. Only trim an incomplete
	// final rune; invalid bytes elsewhere must still open in Hex.
	if c.Query("format") != "hex" && size > int64(n) && bytes.IndexByte(buf, 0) < 0 && !utf8.Valid(buf) {
		for trim := 1; trim < utf8.UTFMax && trim <= len(buf); trim++ {
			if !utf8.FullRune(buf[len(buf)-trim:]) && utf8.Valid(buf[:len(buf)-trim]) {
				buf = buf[:len(buf)-trim]
				break
			}
		}
	}

	body := fileContent{Path: rel, Size: size, Partial: size > int64(n)}
	if c.Query("format") == "hex" || bytes.IndexByte(buf, 0) >= 0 || !utf8.Valid(buf) {
		body.Binary = true
		body.Hex = hex.EncodeToString(buf)
		body.Version = fmt.Sprintf("%x", sha256.Sum256(buf))
	} else {
		body.Content = string(buf)
	}
	return c.JSON(body)
}

// workingFile reads up to maxFileBytes of the file on disk, and its size.
func (s *Server) workingFile(c *fiber.Ctx, rel string) ([]byte, int64, error) {
	root, err := s.projectRoot(c)
	if err != nil {
		return nil, 0, err
	}
	abs, err := resolveReadableFile(root, rel)
	if err != nil {
		return nil, 0, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, 0, badRequest("cannot read %s: %v", rel, err)
	}
	if info.IsDir() {
		return nil, 0, badRequest("%s is a directory", rel)
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, 0, badRequest("cannot read %s: %v", rel, err)
	}
	defer f.Close()
	buf, err := readHead(f, info.Size(), maxFileBytes)
	if err != nil {
		return nil, 0, badRequest("cannot read %s: %v", rel, err)
	}
	return buf, info.Size(), nil
}

// readHead reads up to max bytes. The buffer is sized from the reported size,
// so a small file costs what it holds rather than the whole cap; a file that
// reports no size, or grows while it is read, still reads up to the cap.
func readHead(r io.Reader, size int64, max int) ([]byte, error) {
	var buf bytes.Buffer
	// MinRead spare bytes let the read that finds the end fit without growing.
	buf.Grow(int(min(size, int64(max))) + bytes.MinRead)
	_, err := buf.ReadFrom(io.LimitReader(r, int64(max)))
	return buf.Bytes(), err
}

// revisionFile reads the file as one commit left it, for the preview of a
// file opened from that commit: up to maxFileBytes of it, and its size.
func (s *Server) revisionFile(c *fiber.Ctx) (string, []byte, int64, error) {
	root, rel, _, err := s.previewFilePath(c)
	if err != nil {
		return "", nil, 0, err
	}
	buf, size, err := gitHead(root, c.Query("rev"), rel, maxFileBytes)
	return rel, buf, size, err
}

// gitHead reads the first max bytes of a file as one revision left it, and
// the file's whole size.
func gitHead(root, rev, rel string, max int) ([]byte, int64, error) {
	if !isGitRepo(root) {
		return nil, 0, badRequest("%s is not a git repository", root)
	}
	if !rawRev.MatchString(rev) {
		return nil, 0, badRequest("invalid revision")
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "show", rev+":"+filepath.ToSlash(filepath.Clean(rel)))
	cmd.Dir = root
	out := &head{max: max}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, 0, fiber.NewError(fiber.StatusNotFound, fmt.Sprintf("%s is not in %s", rel, rev))
	}
	return out.buf.Bytes(), out.size, nil
}

// head keeps the first max bytes of a command's output and counts the rest.
type head struct {
	buf  bytes.Buffer
	max  int
	size int64
}

func (w *head) Write(p []byte) (int, error) {
	w.size += int64(len(p))
	if room := w.max - w.buf.Len(); room > 0 {
		w.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

type savedFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// saveProjectFile writes an edited file back. What was never read whole is
// never written back. Hex saves replace bytes without changing the size and
// compare the loaded version before replacing the file atomically.
func (s *Server) saveProjectFile(c *fiber.Ctx) error {
	root, err := s.projectRoot(c)
	if err != nil {
		return err
	}
	rel := c.Query("path")
	abs, err := resolveInRoot(root, rel)
	if err != nil {
		return err
	}
	var body struct {
		Content *string `json:"content"`
		Hex     *string `json:"hex"`
		Version string  `json:"version"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if (body.Content == nil) == (body.Hex == nil) {
		return badRequest("exactly one of content or hex is required")
	}
	var data []byte
	if body.Hex != nil {
		if len(*body.Hex) > maxFileBytes*2 {
			return badRequest("%s is too large to edit", rel)
		}
		data, err = hex.DecodeString(*body.Hex)
		if err != nil {
			return badRequest("invalid hex bytes")
		}
	} else {
		data = []byte(*body.Content)
	}
	if len(data) > maxFileBytes {
		return badRequest("%s is larger than the %d MiB edit limit", rel, maxFileBytes>>20)
	}

	// A new file inherits the usual 0644; an existing one keeps its own bits.
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(abs); err == nil {
		if info.IsDir() {
			return badRequest("%s is a directory", rel)
		}
		if info.Size() > int64(maxFileBytes) {
			return badRequest("%s is too large to edit", rel)
		}
		if body.Hex != nil {
			file, err := os.Open(abs)
			if err != nil {
				return badRequest("cannot read %s: %v", rel, err)
			}
			original, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
			file.Close()
			if err != nil {
				return badRequest("cannot read %s: %v", rel, err)
			}
			if len(data) != len(original) {
				return badRequest("hex edits must keep the file size")
			}
			if body.Version != fmt.Sprintf("%x", sha256.Sum256(original)) {
				return fiber.NewError(fiber.StatusConflict, "file changed on disk; reopen it before saving")
			}
		} else if binary, err := looksBinary(abs); err != nil || binary {
			return badRequest("%s is not a text file", rel)
		}
		mode = info.Mode().Perm()
	} else if body.Hex != nil || !os.IsNotExist(err) {
		return badRequest("cannot write %s: %v", rel, err)
	}

	if err := writeAtomic(abs, data, mode); err != nil {
		return badRequest("cannot write %s: %v", rel, err)
	}
	version := ""
	if body.Hex != nil {
		version = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	return c.JSON(struct {
		savedFile
		Version string `json:"version,omitempty"`
	}{savedFile{Path: rel, Size: int64(len(data))}, version})
}

// writeAtomic replaces a file in one step, so a failed write leaves the
// original where it was rather than half of the new contents.
func writeAtomic(abs string, data []byte, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(abs), "."+filepath.Base(abs)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // a no-op once the rename has moved it
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, mode); err != nil {
		return err
	}
	return os.Rename(name, abs)
}

// Text saves use the same NUL and UTF-8 checks as the file preview.
func looksBinary(abs string) (bool, error) {
	f, err := os.Open(abs)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	return len(buf) > maxFileBytes || bytes.IndexByte(buf, 0) >= 0 || !utf8.Valid(buf), err
}

func isGitRepo(root string) bool {
	_, err := os.Stat(filepath.Join(root, ".git"))
	return err == nil
}

func runGit(dir string, args ...string) (string, error) {
	return runGitWithTimeout(dir, gitTimeout, args...)
}

func runGitWithTimeout(dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// --no-optional-locks keeps a read from writing: `git status` otherwise
	// refreshes the index on disk, which the filesystem watcher would see as
	// a change, refresh for, and see again.
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks"}, args...)...)
	cmd.Dir = dir
	process.Configure(cmd)
	cmd.Cancel = func() error { return process.Kill(cmd.Process) }
	// Hooks and transport helpers can inherit Git's output pipes. Bound the
	// drain time so they cannot keep a checkout locked after Git exits.
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Output is returned even on a non-zero status: git diff signals "there
	// are differences" that way, and the caller decides what that means.
	if err := cmd.Run(); err != nil {
		// ErrWaitDelay means Git exited successfully. Push callers only need
		// that exit status, so incomplete output does not change the result.
		if err == exec.ErrWaitDelay && len(args) > 0 && args[0] == "push" {
			return stdout.String(), nil
		}
		return stdout.String(), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err,
			strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// gitList runs a git listing and keeps at most max of its paths, the shallowest
// ones: a listing too large to carry whole keeps its upper levels, as walkFiles
// does, rather than git's first lines. Git prints in byte order, which is depth
// first — node_modules/ would fill the cap before a single file of src/.
//
// Which paths are shallowest is only known at the end, so git is read to the
// end, holding no more than max lines on the way. Running out of time cuts the
// listing with what was read by then.
func gitList(dir string, max int, args ...string) ([]string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks"}, args...)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	keep := shallowest{max: max}
	scan := bufio.NewScanner(stdout)
	for scan.Scan() {
		keep.add(scan.Text())
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return keep.list(), true, nil
		}
		return nil, false, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err,
			strings.TrimSpace(stderr.String()))
	}
	return keep.list(), keep.cut, nil
}

// shallowest keeps the max least nested of the paths it is given. Until there
// are more than that it is a plain list in the order given. Past it, paths are
// held by depth, and one deeper than everything kept is dropped while a
// shallower one pushes out the last of the deepest.
type shallowest struct {
	max     int
	lines   []string
	byDepth [][]string
	deepest int
	cut     bool
}

func (s *shallowest) add(path string) {
	if !s.cut {
		if len(s.lines) < s.max {
			s.lines = append(s.lines, path)
			return
		}
		s.cut = true
		for _, line := range s.lines {
			s.put(line)
		}
		s.lines = nil
	}
	if strings.Count(path, "/") >= s.deepest {
		return
	}
	s.put(path)
	last := s.byDepth[s.deepest]
	s.byDepth[s.deepest] = last[:len(last)-1]
	for len(s.byDepth[s.deepest]) == 0 {
		s.deepest--
	}
}

func (s *shallowest) put(path string) {
	depth := strings.Count(path, "/")
	for len(s.byDepth) <= depth {
		s.byDepth = append(s.byDepth, nil)
	}
	s.byDepth[depth] = append(s.byDepth[depth], path)
	if depth > s.deepest {
		s.deepest = depth
	}
}

// list is the kept paths in byte order, which is how git gave them and what
// hasUnder searches.
func (s *shallowest) list() []string {
	if !s.cut {
		if s.lines == nil {
			return []string{}
		}
		return s.lines
	}
	out := []string{}
	for _, level := range s.byDepth {
		out = append(out, level...)
	}
	sort.Strings(out)
	return out
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// maxRawBytes bounds a preview. Files are read whole into memory to be sent,
// so this is the largest one the pane will show rather than a limit on what
// the project may contain. A larger table sends its first maxRawBytes.
const maxRawBytes = 16 << 20 // 16 MiB

// rawTypes is every image and font the raw endpoint serves, and the content type each
// is served as: an allowlist rather than a sniff, because these bytes come
// back on the app's own origin. SVG is deliberately absent — it is markup and
// can carry scripts, so its preview renders the text of the open tab instead
// of a URL that could also be opened on its own.
var rawTypes = map[string]string{
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".avif":  "image/avif",
	".bmp":   "image/bmp",
	".ico":   "image/x-icon",
	".apng":  "image/apng",
	".ttf":   "font/ttf",
	".otf":   "font/otf",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

// tableTypes are the text tables the raw endpoint serves. A file too large
// for the JSON file endpoint reaches the CSV preview this way, as plain bytes.
var tableTypes = map[string]string{
	".csv": "text/csv; charset=utf-8",
	".tsv": "text/tab-separated-values; charset=utf-8",
}

// rawRev bounds what may reach git as a revision: a hex hash or HEAD, either
// optionally with a ^ for its parent, which is the baseline side of a commit's
// image diff.
var rawRev = regexp.MustCompile(`^(HEAD|[0-9a-f]{4,40})\^?$`)

// projectRawFile serves bytes for file previews and image diffs. rev selects
// a revision instead of the working tree.
func (s *Server) projectRawFile(c *fiber.Ctx) error {
	root, rel, abs, err := s.previewFilePath(c)
	if err != nil {
		return err
	}
	ext := strings.ToLower(filepath.Ext(rel))
	kind := rawTypes[ext]
	if ext == ".pdf" {
		// PDF.js fetches the bytes. A direct navigation should download them.
		kind = "application/pdf"
	}
	table := tableTypes[ext]
	if table != "" {
		kind = table
	}
	if kind == "" {
		return badRequest("%s is not an image, font, PDF or table agenttik renders", rel)
	}
	var data []byte
	if table != "" {
		// The first rows of a table are worth showing, unlike half a picture.
		var partial bool
		data, partial, err = rawHead(root, abs, rel, c.Query("rev"))
		if partial {
			c.Set("X-Partial", "true")
		}
	} else {
		data, err = rawFile(root, abs, rel, c.Query("rev"))
	}
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, kind)
	if ext == ".pdf" {
		c.Set(fiber.HeaderContentDisposition, "attachment")
	}
	// The file is local and an agent can rewrite it at any moment, so a copy
	// held in the browser would keep showing what is no longer there.
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Send(data)
}

// rawFile reads the working copy, or the revision asked for.
func rawFile(root, abs, rel, rev string) ([]byte, error) {
	if rev == "" {
		info, err := os.Stat(abs)
		if err != nil {
			return nil, badRequest("cannot read %s: %v", rel, err)
		}
		if info.Size() > maxRawBytes {
			return nil, badRequest("%s is larger than the %d MiB preview limit", rel, maxRawBytes>>20)
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return nil, badRequest("cannot read %s: %v", rel, err)
		}
		return data, nil
	}
	if !isGitRepo(root) {
		return nil, badRequest("%s is not a git repository", root)
	}
	if !rawRev.MatchString(rev) {
		return nil, badRequest("invalid revision")
	}
	// A file that is not in that revision is the ordinary answer for one side
	// of a diff — an image just added, or one deleted — so it is a plain not
	// found, which the pane showing it draws as an empty side.
	data, err := gitBlob(root, rev+":"+filepath.ToSlash(filepath.Clean(rel)))
	if err != nil {
		return nil, fiber.NewError(fiber.StatusNotFound, fmt.Sprintf("%s is not in %s", rel, rev))
	}
	return data, nil
}

// rawHead reads the first maxRawBytes of the working copy, or of the revision
// asked for, and whether there is more.
func rawHead(root, abs, rel, rev string) ([]byte, bool, error) {
	if rev == "" {
		f, err := os.Open(abs)
		if err != nil {
			return nil, false, badRequest("cannot read %s: %v", rel, err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, false, badRequest("cannot read %s: %v", rel, err)
		}
		// One byte past the cap tells a file that ends there from a longer one.
		data, err := readHead(f, info.Size(), maxRawBytes+1)
		if err != nil {
			return nil, false, badRequest("cannot read %s: %v", rel, err)
		}
		if len(data) > maxRawBytes {
			return data[:maxRawBytes], true, nil
		}
		return data, false, nil
	}
	data, size, err := gitHead(root, rev, rel, maxRawBytes)
	return data, size > int64(len(data)), err
}

// gitBlob reads one path at one revision as bytes. runGit hands back a string,
// and an image is not one.
func gitBlob(root, spec string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "show", spec)
	cmd.Dir = root
	out := &capped{max: maxRawBytes}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git show %s: %v: %s", spec, err, strings.TrimSpace(stderr.String()))
	}
	return out.buf.Bytes(), nil
}

// capped collects a command's output up to a limit, so a blob far larger than
// anything the pane could show is refused while it streams rather than after
// it is all in memory.
type capped struct {
	buf bytes.Buffer
	max int
}

func (w *capped) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		return 0, fmt.Errorf("output is larger than %d bytes", w.max)
	}
	return w.buf.Write(p)
}
