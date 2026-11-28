// Package repos answers "which repository is this work for?": it finds the
// code-host repositories a ticket links to, identifies local checkouts by
// their origin remote, and refuses to plan a ticket in a checkout of a
// different repository.
package repos

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// linkRE finds repository links: https://host/a/b, git@host:a/b.git and
// bare host/a/b. Hosts are filtered afterwards (see Mentioned).
var linkRE = regexp.MustCompile(`(?i)(?:https?://|ssh://git@|git@)?((?:[a-z0-9-]+\.)+[a-z]{2,})(?::\d+)?[/:]([a-z0-9_.~-]+(?:/[a-z0-9_.~-]+)+)`)

// Mentioned returns the code-host repositories the text links to, in order
// of first mention. A host counts when it is github.com, gitlab.com, has
// "github" or "gitlab" in its name, or is one of extraHosts (a self-hosted
// GitLab, GitHub Enterprise, or the checkout's own host).
func Mentioned(text string, extraHosts ...string) []scm.Repo {
	var out []scm.Repo
	seen := map[string]bool{}
	for _, m := range linkRE.FindAllStringSubmatch(text, -1) {
		host := strings.ToLower(m[1])
		if !codeHost(host, extraHosts) {
			continue
		}
		path := repoPath(host, m[2])
		if path == "" {
			continue
		}
		r := scm.Repo{Host: host, Path: path}
		if k := key(r); !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	return out
}

func codeHost(host string, extra []string) bool {
	if strings.Contains(host, "github") || strings.Contains(host, "gitlab") {
		return true
	}
	for _, e := range extra {
		if e != "" && strings.EqualFold(host, e) {
			return true
		}
	}
	return false
}

// repoPath cuts a link's path down to the repository: owner/name on GitHub,
// everything before "/-/" on GitLab (groups nest).
func repoPath(host, p string) string {
	p = strings.Trim(p, "/.")
	if i := strings.Index(p, "/-/"); i >= 0 {
		p = p[:i]
	}
	parts := strings.Split(p, "/")
	if strings.Contains(host, "github") {
		if len(parts) < 2 {
			return ""
		}
		parts = parts[:2]
	}
	if len(parts) < 2 {
		return ""
	}
	parts[len(parts)-1] = strings.TrimSuffix(parts[len(parts)-1], ".git")
	for _, x := range parts {
		if x == "" || x == "." || x == ".." {
			return ""
		}
	}
	return strings.Join(parts, "/")
}

func key(r scm.Repo) string { return strings.ToLower(r.Host + "/" + strings.Trim(r.Path, "/")) }

// Same reports whether two repos are the same project.
func Same(a, b scm.Repo) bool { return key(a) == key(b) }

// Local is a checkout on this computer.
type Local struct {
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"` // host/owner/name, "" without an origin
	Name   string `json:"name"`             // the remote's last segment, else the folder name
	repo   scm.Repo
	ok     bool
}

// Identify reads a checkout's origin remote.
func Identify(ctx context.Context, path string) Local {
	l := Local{Path: path, Name: lastSegment(path)}
	if r, err := scm.ParseRemote(workspace.RemoteURL(ctx, path)); err == nil {
		l.repo, l.ok = r, true
		l.Remote, l.Name = r.String(), lastSegment(r.Path)
	}
	return l
}

func lastSegment(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// Known resolves candidate paths (from past sessions, plans and Settings) to
// the main checkouts that still exist, without duplicates, sorted by name.
func Known(ctx context.Context, paths []string) []Local {
	var out []Local
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		top, err := workspace.RepoTop(ctx, p)
		if err != nil || seen[top] {
			continue
		}
		if _, err := os.Stat(top); err != nil {
			continue
		}
		seen[top] = true
		out = append(out, Identify(ctx, top))
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// Matching returns the known checkouts of any of want.
func Matching(known []Local, want []scm.Repo) []Local {
	var out []Local
	for _, l := range known {
		if !l.ok {
			continue
		}
		for _, w := range want {
			if Same(l.repo, w) {
				out = append(out, l)
				break
			}
		}
	}
	return out
}

// MismatchError means a ticket links to other repositories than the checkout
// it was about to be planned in.
type MismatchError struct {
	Ticket  string   // the ticket's key, or "This task"
	Path    string   // the chosen checkout
	Remote  string   // its remote
	Wanted  []string // repositories the ticket links to
	Suggest []string // local checkouts of those repositories
}

func (e *MismatchError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s points to %s, but %s is %s.", e.Ticket, strings.Join(e.Wanted, " / "), e.Path, e.Remote)
	if len(e.Suggest) > 0 {
		fmt.Fprintf(&b, " Plan it in %s instead.", strings.Join(e.Suggest, " or "))
	} else {
		fmt.Fprintf(&b, " Clone %s on this computer and plan it there.", e.Wanted[0])
	}
	b.WriteString(" If this checkout is right after all, plan again with force (--force).")
	return b.String()
}

// Check refuses to work on ticket text in the checkout at path when the
// ticket links to repositories and this checkout is none of them. A checkout
// without a recognizable origin, or a ticket without links, always passes.
// known are the local checkouts to suggest from.
func Check(ctx context.Context, label, text, path string, known []Local, extraHosts ...string) error {
	here := Identify(ctx, path)
	if !here.ok {
		return nil
	}
	wanted := Mentioned(text, append(extraHosts, here.repo.Host)...)
	if len(wanted) == 0 {
		return nil
	}
	for _, w := range wanted {
		if Same(w, here.repo) {
			return nil
		}
	}
	if label == "" {
		label = "This task"
	}
	e := &MismatchError{Ticket: label, Path: path, Remote: here.Remote}
	for _, w := range wanted {
		e.Wanted = append(e.Wanted, w.String())
	}
	for _, l := range Matching(known, wanted) {
		e.Suggest = append(e.Suggest, l.Path)
	}
	return e
}
