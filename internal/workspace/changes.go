package workspace

import (
	"context"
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
func HeadCommit(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "rev-parse", "HEAD")
}
