// Package gitx wraps the git commands the factory needs.
package gitx

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Git struct{ Dir string }

func (g Git) Run(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = g.Dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()+out.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// RepoRoot returns the main working tree of the repository containing dir,
// even when dir is inside a linked worktree.
func RepoRoot(dir string) (string, error) {
	g := Git{Dir: dir}
	common, err := g.Run("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("not inside a git repository (%v)", err)
	}
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common), nil
	}
	return g.Run("rev-parse", "--show-toplevel")
}

// DefaultBranch returns origin's default branch, else the current branch.
func (g Git) DefaultBranch(remote string) string {
	if ref, err := g.Run("symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil {
		return strings.TrimPrefix(ref, remote+"/")
	}
	if b, err := g.Run("rev-parse", "--abbrev-ref", "HEAD"); err == nil && b != "HEAD" {
		return b
	}
	return "main"
}

func (g Git) Head() (string, error) { return g.Run("rev-parse", "HEAD") }

func (g Git) WorktreeAdd(path, branch, start string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	_, err := g.Run("worktree", "add", "-b", branch, path, start)
	return err
}

func (g Git) WorktreeRemove(path string) {
	_, _ = g.Run("worktree", "remove", "--force", path)
	_ = os.RemoveAll(path)
	_, _ = g.Run("worktree", "prune")
}

func (g Git) DeleteBranch(branch string) { _, _ = g.Run("branch", "-D", branch) }

// CommitAll stages everything and commits; returns false if there was nothing to commit.
func (g Git) CommitAll(msg string) (bool, error) {
	if _, err := g.Run("add", "-A"); err != nil {
		return false, err
	}
	if _, err := g.Run("diff", "--cached", "--quiet"); err == nil {
		return false, nil
	}
	_, err := g.Run("commit", "-q", "--no-verify", "-m", msg)
	return err == nil, err
}

// Merge merges branch into the current branch. conflict=true leaves the merge in progress.
func (g Git) Merge(branch, msg string) (conflict bool, err error) {
	_, err = g.Run("merge", "--no-ff", "--no-edit", "-m", msg, branch)
	if err == nil {
		return false, nil
	}
	if files, _ := g.ConflictedFiles(); len(files) > 0 {
		return true, nil
	}
	return false, err
}

func (g Git) ConflictedFiles() ([]string, error) {
	out, err := g.Run("diff", "--name-only", "--diff-filter=U")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

func (g Git) MergeAbort() { _, _ = g.Run("merge", "--abort") }

// Diff returns the change from base to HEAD plus uncommitted changes.
func (g Git) Diff(base string, maxBytes int) string {
	out, _ := g.Run("diff", base)
	stat, _ := g.Run("diff", "--stat", base)
	if len(out) > maxBytes {
		out = out[:maxBytes] + "\n\n[diff truncated; read the files directly for the rest]"
	}
	return stat + "\n\n" + out
}

func (g Git) Push(remote, branch string) error {
	_, err := g.Run("push", "-u", remote, branch)
	return err
}

func (g Git) HasRemote(remote string) bool {
	_, err := g.Run("remote", "get-url", remote)
	return err == nil
}

// EnsureExcluded adds patterns to .git/info/exclude so run data never shows up in git status.
func (g Git) EnsureExcluded(patterns ...string) error {
	common, err := g.Run("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	path := filepath.Join(common, "info", "exclude")
	b, _ := os.ReadFile(path)
	content := string(b)
	var add []string
	for _, p := range patterns {
		if !containsLine(content, p) {
			add = append(add, p)
		}
	}
	if len(add) == 0 {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += strings.Join(add, "\n") + "\n"
	return os.WriteFile(path, []byte(content), 0o644)
}

func containsLine(content, line string) bool {
	for _, l := range strings.Split(content, "\n") {
		if strings.TrimSpace(l) == line {
			return true
		}
	}
	return false
}

// AppendLines appends lines to a text file if missing (used for .gitignore).
func AppendLines(path string, lines ...string) (bool, error) {
	b, _ := os.ReadFile(path)
	content := string(b)
	changed := false
	for _, l := range lines {
		if !containsLine(content, l) {
			if content != "" && !strings.HasSuffix(content, "\n") {
				content += "\n"
			}
			content += l + "\n"
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	return true, os.WriteFile(path, []byte(content), 0o644)
}

// Pull fast-forwards the local branch to remote/branch. When the branch is checked out
// in dir it pulls (touching the working tree); otherwise it only moves the ref.
func (g Git) Pull(remote, branch string) error {
	if cur, _ := g.Run("rev-parse", "--abbrev-ref", "HEAD"); cur == branch {
		_, err := g.Run("pull", "--ff-only", remote, branch)
		return err
	}
	_, err := g.Run("fetch", remote, branch+":"+branch)
	return err
}
