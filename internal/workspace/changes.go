package workspace

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// FileChange is one file in a branch's changes, as git --numstat sees it.
type FileChange struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
}

// Changes is what a branch did since base: its commits and files.
type Changes struct {
	Head    string       `json:"head"`
	Commits []string     `json:"commits"` // "abc1234 Subject", newest first
	More    int          `json:"more,omitempty"`
	Files   []FileChange `json:"files"`
	Added   int          `json:"added"`
	Deleted int          `json:"deleted"`
	Dirty   bool         `json:"dirty,omitempty"` // some of the changes are not committed yet
}

const maxCommits, maxFiles = 30, 60

// ChangesTo summarises the work on HEAD in dir that target (a branch name)
// does not have: everything since HEAD left origin/<target> (or the local
// <target>), so a branch rebased onto another one is still measured right.
// since, when set and on HEAD's history after that point, narrows it to the
// work since that commit (an agent continuing an existing PR).
func ChangesTo(ctx context.Context, dir, target, since string) (Changes, error) {
	base := ""
	for _, ref := range []string{"origin/" + target, target} {
		if target == "" {
			break
		}
		if mb, err := git(ctx, dir, "merge-base", "HEAD", ref); err == nil {
			base = mb
			break
		}
	}
	if since != "" && base != "" {
		if _, err := git(ctx, dir, "merge-base", "--is-ancestor", base, since); err == nil {
			if _, err := git(ctx, dir, "merge-base", "--is-ancestor", since, "HEAD"); err == nil {
				base = since
			}
		}
	}
	if base == "" {
		base = since
	}
	return BranchChanges(ctx, dir, base)
}

// ChangedFileCount is how many files differ between HEAD and where it left
// target (no cap).
func ChangedFileCount(ctx context.Context, dir, target string) (int, error) {
	for _, ref := range []string{"origin/" + target, target} {
		if out, err := git(ctx, dir, "diff", "--name-only", ref+"...HEAD"); err == nil {
			if out == "" {
				return 0, nil
			}
			return len(strings.Split(out, "\n")), nil
		}
	}
	return 0, fmt.Errorf("no %s branch", target)
}

// BranchChanges summarises HEAD in dir against base (a commit or ref). With
// no base it uses where HEAD left origin's default branch.
func BranchChanges(ctx context.Context, dir, base string) (Changes, error) {
	head, err := git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return Changes{}, err
	}
	if base == "" {
		def := DefaultBranch(ctx, dir)
		for _, ref := range []string{"origin/" + def, def} {
			if mb, err := git(ctx, dir, "merge-base", "HEAD", ref); err == nil {
				base = mb
				break
			}
		}
	}
	c := Changes{Head: head}
	if base == "" {
		return c, nil
	}
	if out, err := git(ctx, dir, "log", "--format=%h %s", base+"..HEAD"); err == nil && out != "" {
		lines := strings.Split(out, "\n")
		if len(lines) > maxCommits {
			c.More = len(lines) - maxCommits
			lines = lines[:maxCommits]
		}
		c.Commits = lines
	}
	if out, err := git(ctx, dir, "diff", "--numstat", base); err == nil && out != "" {
		for _, l := range strings.Split(out, "\n") {
			f := strings.SplitN(l, "\t", 3)
			if len(f) != 3 {
				continue
			}
			fc := FileChange{Path: f[2]}
			if f[0] == "-" {
				fc.Binary = true
			} else {
				fc.Added, _ = strconv.Atoi(f[0])
				fc.Deleted, _ = strconv.Atoi(f[1])
			}
			c.Added += fc.Added
			c.Deleted += fc.Deleted
			if len(c.Files) < maxFiles {
				c.Files = append(c.Files, fc)
			}
		}
	}
	c.Dirty, _ = Dirty(ctx, dir)
	return c, nil
}

// HeadCommit returns HEAD's commit in dir.
// Commit is one commit: its id and subject line.
type Commit struct{ SHA, Subject string }

// NotIn lists the commits on dir's HEAD whose changes upstream does not have
// yet (git cherry: a commit already cherry-picked there does not count),
// oldest first.
func NotIn(ctx context.Context, dir, upstream string) ([]Commit, error) {
	out, err := git(ctx, dir, "cherry", "-v", upstream, "HEAD")
	if err != nil {
		return nil, err
	}
	var cs []Commit
	for _, l := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(l, "+ ")
		if !ok {
			continue
		}
		sha, subject, _ := strings.Cut(rest, " ")
		cs = append(cs, Commit{SHA: sha, Subject: subject})
	}
	return cs, nil
}

func HeadCommit(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "rev-parse", "HEAD")
}
