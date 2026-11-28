// Package scm is the port for code hosts (GitHub, GitLab): pull/merge
// requests and CI. Adapters live in subpackages and import only domain and scm.
package scm

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// Repo identifies a repository on a host. Path is "owner/repo" on GitHub and
// "group/subgroup/repo" on GitLab.
type Repo struct {
	Host string
	Path string
}

func (r Repo) String() string { return r.Host + "/" + r.Path }

// ErrNoPR means no PR/MR exists for the branch yet.
var ErrNoPR = errors.New("no pull request for this branch")

// OpenRequest describes a PR/MR to create.
type OpenRequest struct {
	Head, Base, Title, Body string
	Draft                   bool
}

// Provider is one code host.
type Provider interface {
	Name() string
	// Handles reports whether this provider serves repositories on host.
	Handles(host string) bool
	// FindPR returns the most recent PR/MR whose source branch is branch.
	FindPR(ctx context.Context, repo Repo, branch string) (domain.PullRequest, error)
	// OpenPR creates a PR/MR, or returns the open one for the same branch.
	OpenPR(ctx context.Context, repo Repo, req OpenRequest) (domain.PullRequest, error)
	// Observe refreshes state, draft flag, head commit and CI checks.
	Observe(ctx context.Context, repo Repo, number int) (domain.PullRequest, error)
	// LogTail returns the last lines of a failed check's log ("" if unavailable).
	LogTail(ctx context.Context, repo Repo, check domain.Check, lines int) string
	// ReviewComments returns open review remarks: inline comments and review
	// summaries on GitHub, unresolved discussion notes on GitLab.
	ReviewComments(ctx context.Context, repo Repo, number int) ([]domain.ReviewComment, error)
	// Reply answers a comment: in its thread when the host has threads,
	// otherwise as a new comment on the PR/MR.
	Reply(ctx context.Context, repo Repo, number int, to domain.ReviewComment, body string) error
	// Resolve marks a comment's thread resolved (no-op for comments that
	// have no thread, such as GitHub Conversation comments).
	Resolve(ctx context.Context, repo Repo, number int, c domain.ReviewComment) error
	// Comment posts a new comment: on a line of the diff when path and line
	// are set (falling back to a general comment naming the line if the host
	// refuses), otherwise on the PR/MR as a whole.
	Comment(ctx context.Context, repo Repo, pr domain.PullRequest, path string, line int, body string) error
}

// ParseRemote turns a git remote URL into a Repo. It accepts
// git@host:group/repo.git, ssh://git@host[:port]/group/repo.git and
// https://host/group/sub/repo(.git).
func ParseRemote(remote string) (Repo, error) {
	r := strings.TrimSpace(remote)
	if r == "" {
		return Repo{}, errors.New("empty git remote")
	}
	var host, path string
	switch {
	case strings.Contains(r, "://"):
		u, err := url.Parse(r)
		if err != nil {
			return Repo{}, fmt.Errorf("parse remote %q: %w", remote, err)
		}
		host, path = u.Hostname(), u.Path
	case strings.Contains(r, ":") && !strings.HasPrefix(r, "/"):
		at := strings.Index(r, "@")
		colon := strings.Index(r, ":")
		if colon < at {
			return Repo{}, fmt.Errorf("unrecognized remote %q", remote)
		}
		host, path = r[at+1:colon], r[colon+1:]
	default:
		return Repo{}, fmt.Errorf("remote %q is a local path, not a code host", remote)
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || !strings.Contains(path, "/") {
		return Repo{}, fmt.Errorf("unrecognized remote %q", remote)
	}
	return Repo{Host: strings.ToLower(host), Path: path}, nil
}

// Router picks the provider for a repo host.
type Router struct {
	Providers []Provider
}

// For returns the provider that handles repo.Host.
func (r Router) For(repo Repo) (Provider, error) {
	for _, p := range r.Providers {
		if p != nil && p.Handles(repo.Host) {
			return p, nil
		}
	}
	return nil, fmt.Errorf("no code host configured for %s (set ORBYTE_GITLAB_URL for a self-hosted GitLab, or a GitHub/GitLab token)", repo.Host)
}

// Summarize derives the overall CI state from individual checks.
func Summarize(checks []domain.Check, pending func(domain.Check) bool) domain.CIState {
	if len(checks) == 0 {
		return domain.CINone
	}
	anyPending := false
	for _, c := range checks {
		if c.Failed {
			return domain.CIFailing
		}
		if pending(c) {
			anyPending = true
		}
	}
	if anyPending {
		return domain.CIPending
	}
	return domain.CIPassing
}

// Tail keeps the last n lines of s.
func Tail(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
