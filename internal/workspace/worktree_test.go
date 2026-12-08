package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// NewTestRepo makes a git repo with one commit and returns its path.
func newTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "init")
	return dir
}

func TestCreateExcludeRemove(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)
	m := Manager{Root: filepath.Join(t.TempDir(), "wt")}

	wt, err := m.Create(ctx, filepath.Join(repo, "."), "m-abc123")
	if err != nil {
		t.Fatal(err)
	}
	if wt.Branch != "orbyte/m-abc123" || !strings.HasSuffix(wt.Path, filepath.Join("m-abc123")) {
		t.Fatalf("unexpected worktree %+v", wt)
	}
	if err := Exclude(ctx, wt.Path, ".claude/settings.local.json"); err != nil {
		t.Fatal(err)
	}
	if err := Exclude(ctx, wt.Path, ".claude/settings.local.json"); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(wt.Path, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(wt.Path, ".claude", "settings.local.json"), []byte("{}"), 0o644)
	if dirty, err := Dirty(ctx, wt.Path); err != nil || dirty {
		t.Fatalf("excluded hook file should not make the worktree dirty: %v %v", dirty, err)
	}

	if err := os.WriteFile(filepath.Join(wt.Path, "work.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, wt); !errors.Is(err, ErrDirty) {
		t.Fatalf("dirty worktree must not be removed, got %v", err)
	}
	if _, err := os.Stat(wt.Path); err != nil {
		t.Fatal("dirty worktree was deleted")
	}
	os.Remove(filepath.Join(wt.Path, "work.go"))
	if err := m.Remove(ctx, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("clean worktree should be removed")
	}
}

func TestCreateRejectsNonRepo(t *testing.T) {
	if _, err := (Manager{Root: t.TempDir()}).Create(context.Background(), t.TempDir(), "m-x"); err == nil {
		t.Fatal("expected error outside a git repo")
	}
}

func TestRepoTopFromLinkedWorktree(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)
	m := Manager{Root: t.TempDir()}
	wt, err := m.Create(ctx, repo, "abc123")
	if err != nil {
		t.Fatal(err)
	}
	top, err := RepoTop(ctx, filepath.Join(wt.Path))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(repo)
	got, _ := filepath.EvalSymlinks(top)
	if got != want {
		t.Fatalf("RepoTop(worktree) = %s, want the main checkout %s", got, want)
	}
}

// A new agent starts from the base branch as origin has it, not from the
// branch the user's checkout is on (which can hold the user's own commits).
func TestStartPointIgnoresTheCheckoutBranch(t *testing.T) {
	ctx := context.Background()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.email=t@x", "-c", "user.name=t"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin := t.TempDir()
	run(origin, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(origin, "a.txt"), []byte("a"), 0o600)
	run(origin, "add", ".")
	run(origin, "commit", "-qm", "base")
	clone := filepath.Join(t.TempDir(), "clone")
	run(origin, "clone", "-q", origin, clone)
	// Upstream moves on; the user works on their own branch with local commits.
	os.WriteFile(filepath.Join(origin, "b.txt"), []byte("b"), 0o600)
	run(origin, "add", ".")
	run(origin, "commit", "-qm", "upstream")
	run(clone, "checkout", "-q", "-b", "my-feature")
	os.WriteFile(filepath.Join(clone, "mine.txt"), []byte("mine"), 0o600)
	run(clone, "add", ".")
	run(clone, "commit", "-qm", "my own work")

	start := StartPoint(ctx, clone, "")
	if start != "origin/main" {
		t.Fatalf("start point %q, want origin/main", start)
	}
	m := Manager{Root: t.TempDir()}
	wt, err := m.CreateFrom(ctx, clone, "s1", start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "mine.txt")); err == nil {
		t.Fatal("the user's own commit is in the agent's worktree")
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "b.txt")); err != nil {
		t.Fatal("the worktree does not have origin's latest commit")
	}
	if out, err := exec.Command("git", "-C", wt.Path, "config", "--get", "branch."+wt.Branch+".merge").Output(); err == nil {
		t.Fatalf("agent branch tracks %q", out)
	}
}

// If origin was pointed at a different repository, its branch shares no
// history with yours: the agent starts from your local base branch instead.
func TestStartPointRefusesAnUnrelatedOrigin(t *testing.T) {
	ctx := context.Background()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.email=t@x", "-c", "user.name=t"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	mine, other := t.TempDir(), t.TempDir()
	for _, d := range []string{mine, other} {
		run(d, "init", "-q", "-b", "main")
		os.WriteFile(filepath.Join(d, filepath.Base(d)+".txt"), []byte("x"), 0o600)
		run(d, "add", ".")
		run(d, "commit", "-qm", "first")
	}
	run(mine, "remote", "add", "origin", other)
	if got := StartPoint(ctx, mine, "main"); got != "main" {
		t.Fatalf("start point %q: an unrelated origin was used", got)
	}
}
