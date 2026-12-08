// Package workspace creates and removes one git worktree per session.
package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrDirty means a worktree has uncommitted changes and was left in place.
var ErrDirty = errors.New("worktree has uncommitted changes; left in place")

// Worktree describes a created worktree.
type Worktree struct {
	RepoTop string // main checkout the worktree belongs to
	Path    string
	Branch  string
}

// Manager creates worktrees under Root/<repo-name>/<session-id>.
type Manager struct {
	Root string
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// RepoTop resolves the top-level directory of the repo containing path.
func RepoTop(ctx context.Context, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	top, err := git(ctx, abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not inside a git repository", abs)
	}
	// Inside a linked worktree (an agent's own folder, say), the repository
	// is the main checkout the worktree belongs to: new worktrees and plans
	// hang off that, never off another agent's folder.
	if common, err := git(ctx, abs, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil &&
		filepath.Base(common) == ".git" {
		if main := filepath.Dir(common); main != top {
			if _, err := os.Stat(main); err == nil {
				return main, nil
			}
		}
	}
	return top, nil
}

// Create adds a worktree for id on a new branch orbyte/<id>, based on HEAD.
func (m Manager) Create(ctx context.Context, repoPath, id string) (Worktree, error) {
	return m.CreateFrom(ctx, repoPath, id, "HEAD")
}

// CreateFrom is Create starting from startPoint (a branch or commit).
func (m Manager) CreateFrom(ctx context.Context, repoPath, id, startPoint string) (Worktree, error) {
	if startPoint == "" {
		startPoint = "HEAD"
	}
	top, err := RepoTop(ctx, repoPath)
	if err != nil {
		return Worktree{}, err
	}
	if _, err := git(ctx, top, "rev-parse", "--verify", "HEAD"); err != nil {
		return Worktree{}, fmt.Errorf("repository %s has no commits yet", top)
	}
	path := filepath.Join(m.Root, filepath.Base(top), id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Worktree{}, err
	}
	branch := "orbyte/" + id
	// --no-track: a branch made from origin/main must not track main, or a
	// bare `git push` could try to send work there.
	if _, err := git(ctx, top, "worktree", "add", "--no-track", "-b", branch, path, startPoint); err != nil {
		return Worktree{}, err
	}
	return Worktree{RepoTop: top, Path: path, Branch: branch}, nil
}

// Exclude adds patterns to the repo's shared info/exclude so files Orbyte
// writes into worktrees never show up in git status or commits.
func Exclude(ctx context.Context, worktree string, patterns ...string) error {
	common, err := git(ctx, worktree, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(worktree, common)
	}
	path := filepath.Join(common, "info", "exclude")
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(existing), "\n") {
		have[strings.TrimSpace(l)] = true
	}
	var add []string
	for _, p := range patterns {
		if !have[p] {
			add = append(add, p)
		}
	}
	if len(add) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	prefix := ""
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		prefix = "\n"
	}
	_, err = f.WriteString(prefix + "# added by Orbyte\n" + strings.Join(add, "\n") + "\n")
	return err
}

// Dirty reports whether the worktree has uncommitted or untracked changes.
func Dirty(ctx context.Context, path string) (bool, error) {
	out, err := git(ctx, path, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return out != "", nil
}

// Remove deletes a clean worktree. A dirty one is never force-deleted.
func (m Manager) Remove(ctx context.Context, wt Worktree) error {
	if _, err := os.Stat(wt.Path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	dirty, err := Dirty(ctx, wt.Path)
	if err != nil {
		return err
	}
	if dirty {
		return ErrDirty
	}
	_, err = git(ctx, wt.RepoTop, "worktree", "remove", wt.Path)
	return err
}

// RemoteURL returns the origin remote URL, or "" if there is none.
func RemoteURL(ctx context.Context, dir string) string {
	out, err := git(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return out
}

// StartPoint is where a new agent's branch starts: the repository's base
// branch as origin has it (fetched first, so it is current), else the local
// base branch, else HEAD. Not the branch your checkout is on: that can hold
// your own commits, which would then show up in the agent's pull request.
func StartPoint(ctx context.Context, top, base string) string {
	if base == "" {
		base = DefaultBranch(ctx, top)
	}
	if RemoteURL(ctx, top) != "" {
		fetch(ctx, top, base)
		if _, err := git(ctx, top, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base+"^{commit}"); err == nil && related(ctx, top, "origin/"+base) {
			return "origin/" + base
		}
	}
	if _, err := git(ctx, top, "rev-parse", "--verify", "--quiet", "refs/heads/"+base+"^{commit}"); err == nil && related(ctx, top, base) {
		return base
	}
	return "HEAD"
}

// related reports whether ref shares history with HEAD. If origin was
// pointed at another repository, its branch has nothing in common with
// yours, and an agent must not start from it.
func related(ctx context.Context, top, ref string) bool {
	_, err := git(ctx, top, "merge-base", "HEAD", ref)
	return err == nil
}

// fetch updates origin/<branch>, without ever asking for a password and
// giving up after 15 seconds (offline, VPN down): the last fetched copy is
// used then.
func fetch(ctx context.Context, dir, branch string) { _ = FetchBranch(ctx, dir, branch) }

// FetchBranch updates origin/<branch> from origin (no password prompts,
// 15 second limit).
func FetchBranch(ctx context.Context, dir, branch string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "fetch", "--quiet", "--no-tags", "origin",
		"+refs/heads/"+branch+":refs/remotes/origin/"+branch)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=10")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git fetch origin %s: %s", branch, strings.TrimSpace(string(out)+" "+err.Error()))
	}
	return nil
}

// DefaultBranch returns origin's default branch name, falling back to main.
func DefaultBranch(ctx context.Context, dir string) string {
	if out, err := git(ctx, dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimPrefix(out, "origin/")
	}
	for _, b := range []string{"main", "master"} {
		if _, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b); err == nil {
			return b
		}
	}
	return "main"
}

// FirstCommitSubject returns the subject of the first commit on HEAD that is
// not on origin/base, or "" when the branch has no new commits.
func FirstCommitSubject(ctx context.Context, dir, base string) (string, error) {
	out, err := git(ctx, dir, "log", "--reverse", "--format=%s", "origin/"+base+"..HEAD")
	if err != nil {
		out, err = git(ctx, dir, "log", "--reverse", "--format=%s", base+"..HEAD")
		if err != nil {
			return "", err
		}
	}
	if out == "" {
		return "", nil
	}
	return strings.SplitN(out, "\n", 2)[0], nil
}

// Push publishes HEAD to origin as branch and sets upstream.
func Push(ctx context.Context, dir, branch string) error {
	_, err := git(ctx, dir, "push", "-u", "origin", "HEAD:refs/heads/"+branch)
	return err
}
