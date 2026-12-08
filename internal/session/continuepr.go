package session

import (
	"context"
	"fmt"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// A task that links an existing pull or merge request of this repository
// continues it: the Dev agent starts on the PR's branch, with its earlier
// commits, and pushes back to that branch, so the same PR updates instead of
// a second one being opened.

// existingPR returns the open PR linked in text to continue, or nil. note,
// when set, says why a linked PR is not continued (merged, closed, a fork).
func (m Manager) existingPR(ctx context.Context, top, text string, all []domain.Session) (*domain.PullRequest, string, error) {
	repo, err := scm.ParseRemote(workspace.RemoteURL(ctx, top))
	if err != nil {
		return nil, "", nil
	}
	var link *scm.PRLink
	for _, l := range scm.PRLinks(text) {
		if scm.SameRepo(l.Repo, repo) {
			l := l
			link = &l
			break
		}
	}
	if link == nil {
		return nil, "", nil
	}
	kind := prKind(repo)
	prov, err := m.SCM.For(repo)
	if err != nil {
		return nil, "", fmt.Errorf("the task links %s %s, but Orbyte can't read it (%v). Connect %s in Settings › Connections so the agent can continue it, or remove the link to start a new one", kind, link.URL, err, repo.Host)
	}
	pr, err := prov.Observe(ctx, repo, link.Number)
	if err != nil {
		return nil, "", fmt.Errorf("the task links %s %s, but Orbyte can't read it: %v", kind, link.URL, err)
	}
	switch {
	case pr.State == domain.PRMerged:
		return nil, fmt.Sprintf("Note from Orbyte: %s %s is already merged, so this work goes on a new branch from the base branch and needs a new %s.", kind, link.URL, kind), nil
	case pr.State == domain.PRClosed:
		return nil, fmt.Sprintf("Note from Orbyte: %s %s is closed, so this work goes on a new branch and needs a new %s.", kind, link.URL, kind), nil
	case pr.Fork || pr.HeadBranch == "":
		return nil, fmt.Sprintf("Note from Orbyte: %s %s comes from a fork, which Orbyte can't push to, so this work goes on a new branch and needs a new %s.", kind, link.URL, kind), nil
	}
	for _, s := range all {
		if s.Role != domain.RoleDev || s.Terminated || s.Archived || s.Activity == domain.ActivityExited {
			continue
		}
		if s.PR != nil && s.PR.URL == pr.URL || s.RepoPath == top && s.RemoteBranch() == pr.HeadBranch {
			return nil, "", fmt.Errorf("%w: %s is already working on %s. Send it the request (orbyte send %s \"...\") instead", ErrSameTicket, s.Name, pr.URL, s.Name)
		}
	}
	if err := workspace.FetchBranch(ctx, top, pr.HeadBranch); err != nil {
		return nil, "", fmt.Errorf("could not fetch the branch of %s (%s): %v", pr.URL, pr.HeadBranch, err)
	}
	if pr.URL == "" {
		pr.URL = link.URL
	}
	return &pr, "", nil
}

// continuePrompt tells the agent it is continuing a PR, before its task.
func continuePrompt(pr domain.PullRequest) string {
	kind := "pull request"
	if pr.Provider == "gitlab" {
		kind = "merge request"
	}
	return fmt.Sprintf("This continues an existing %s: %s (branch %s). Your folder is on that branch with its earlier commits. "+
		"Make the changes on top of them and commit. Push with `git push origin HEAD:%s` (or `orbyte pr open`): that updates the same %s. "+
		"Do not create another branch or open a new %s.", kind, pr.URL, pr.HeadBranch, pr.HeadBranch, kind, kind)
}

func prKind(r scm.Repo) string {
	if strings.Contains(r.Host, "github") {
		return "pull request"
	}
	return "merge request"
}
