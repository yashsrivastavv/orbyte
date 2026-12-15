// Package gitlab is Orbyte's GitLab adapter for gitlab.com and self-hosted
// instances (REST API v4, personal or project access token).
package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/scm"
)

// Config for GitLab. BaseURL defaults to https://gitlab.com; set it to your
// instance, e.g. https://gitlab.company.com.
type Config struct {
	BaseURL string
	Token   string
}

// Provider implements scm.Provider for GitLab merge requests and pipelines.
type Provider struct {
	api  string
	host string
	c    scm.Client
}

// New returns a GitLab provider, or an error if no token is set.
func New(cfg Config, hc *http.Client) (*Provider, error) {
	if cfg.Token == "" {
		return nil, errors.New("gitlab: no token (add one in Settings › GitHub and GitLab)")
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = "https://gitlab.com"
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("gitlab: invalid URL %q", cfg.BaseURL)
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Provider{api: base + "/api/v4", host: strings.ToLower(u.Hostname()),
		c: scm.Client{HTTP: hc, Host: "gitlab (" + u.Host + ")", Headers: map[string]string{"PRIVATE-TOKEN": cfg.Token}}}, nil
}

func (p *Provider) Name() string             { return "gitlab" }
func (p *Provider) Handles(host string) bool { return strings.EqualFold(host, p.host) }

// project URL-encodes "group/sub/repo" as GitLab's project id.
func (p *Provider) project(r scm.Repo, rest string) string {
	return p.api + "/projects/" + strings.ReplaceAll(url.PathEscape(r.Path), "/", "%2F") + rest
}

type glMR struct {
	IID          int    `json:"iid"`
	WebURL       string `json:"web_url"`
	Title        string `json:"title"`
	State        string `json:"state"`
	Draft        bool   `json:"draft"`
	WIP          bool   `json:"work_in_progress"`
	HasConflicts bool   `json:"has_conflicts"`
	SHA          string `json:"sha"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	SourceProj   int64  `json:"source_project_id"`
	TargetProj   int64  `json:"target_project_id"`
	Author       struct {
		Username string `json:"username"`
	} `json:"author"`
	DiffRefs *struct {
		BaseSHA  string `json:"base_sha"`
		HeadSHA  string `json:"head_sha"`
		StartSHA string `json:"start_sha"`
	} `json:"diff_refs"`
	HeadPipeline *struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	} `json:"head_pipeline"`
}

// FindPR looks up the newest MR whose source branch is branch.
func (p *Provider) FindPR(ctx context.Context, r scm.Repo, branch string) (domain.PullRequest, error) {
	q := url.Values{"source_branch": {branch}, "state": {"all"}, "order_by": {"created_at"}, "sort": {"desc"}, "per_page": {"1"}}
	var mrs []glMR
	if err := p.c.JSON(ctx, "GET", p.project(r, "/merge_requests?"+q.Encode()), nil, &mrs); err != nil {
		return domain.PullRequest{}, err
	}
	if len(mrs) == 0 {
		return domain.PullRequest{}, scm.ErrNoPR
	}
	return p.Observe(ctx, r, mrs[0].IID)
}

// PRsForCommit lists the MRs that contain sha, newest first.
func (p *Provider) PRsForCommit(ctx context.Context, r scm.Repo, sha string) ([]int, error) {
	var mrs []glMR
	if err := p.c.JSON(ctx, "GET", p.project(r, "/repository/commits/"+url.PathEscape(sha)+"/merge_requests"), nil, &mrs); err != nil {
		return nil, err
	}
	out := make([]int, 0, len(mrs))
	for _, x := range mrs {
		out = append(out, x.IID)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return out, nil
}

// OpenPR creates an MR, or returns the open one for the same branch.
func (p *Provider) OpenPR(ctx context.Context, r scm.Repo, req scm.OpenRequest) (domain.PullRequest, error) {
	if existing, err := p.FindPR(ctx, r, req.Head); err == nil && existing.State == domain.PROpen {
		return existing, nil
	} else if err != nil && !errors.Is(err, scm.ErrNoPR) {
		return domain.PullRequest{}, err
	}
	title := req.Title
	if req.Draft && !strings.HasPrefix(strings.ToLower(title), "draft:") {
		title = "Draft: " + title
	}
	var created glMR
	body := map[string]any{"source_branch": req.Head, "target_branch": req.Base, "title": title, "description": req.Body}
	if err := p.c.JSON(ctx, "POST", p.project(r, "/merge_requests"), body, &created); err != nil {
		return domain.PullRequest{}, err
	}
	return p.Observe(ctx, r, created.IID)
}

// Observe refreshes the MR and the jobs of its head pipeline.
func (p *Provider) Observe(ctx context.Context, r scm.Repo, iid int) (domain.PullRequest, error) {
	var mr glMR
	if err := p.c.JSON(ctx, "GET", p.project(r, fmt.Sprintf("/merge_requests/%d", iid)), nil, &mr); err != nil {
		return domain.PullRequest{}, err
	}
	pr := domain.PullRequest{Provider: "gitlab", Author: mr.Author.Username, Number: mr.IID, URL: mr.WebURL, Title: mr.Title,
		Draft: mr.Draft || mr.WIP, HeadSHA: mr.SHA, State: domain.PROpen, CI: domain.CINone, ObservedAt: time.Now(),
		Conflict: mr.HasConflicts, HeadBranch: mr.SourceBranch, BaseBranch: mr.TargetBranch, Fork: mr.SourceProj != mr.TargetProj}
	switch mr.State {
	case "merged":
		pr.State = domain.PRMerged
	case "closed", "locked":
		pr.State = domain.PRClosed
	}
	if mr.HeadPipeline == nil {
		return pr, nil
	}
	var jobs []struct {
		ID           int64  `json:"id"`
		Name         string `json:"name"`
		Stage        string `json:"stage"`
		Status       string `json:"status"`
		WebURL       string `json:"web_url"`
		AllowFailure bool   `json:"allow_failure"`
	}
	path := fmt.Sprintf("/pipelines/%d/jobs?per_page=100", mr.HeadPipeline.ID)
	if err := p.c.JSON(ctx, "GET", p.project(r, path), nil, &jobs); err != nil {
		return domain.PullRequest{}, err
	}
	for _, j := range jobs {
		pr.Checks = append(pr.Checks, domain.Check{
			ID: fmt.Sprint(j.ID), Name: j.Stage + ":" + j.Name, Status: j.Status, URL: j.WebURL,
			Failed: j.Status == "failed" && !j.AllowFailure,
		})
	}
	pr.CI = scm.Summarize(pr.Checks, func(c domain.Check) bool {
		switch c.Status {
		case "created", "pending", "running", "preparing", "waiting_for_resource", "scheduled":
			return true
		}
		return false
	})
	if len(pr.Checks) == 0 {
		switch mr.HeadPipeline.Status {
		case "failed":
			pr.CI = domain.CIFailing
		case "success":
			pr.CI = domain.CIPassing
		case "running", "pending", "created":
			pr.CI = domain.CIPending
		}
	}
	return pr, nil
}

// LogTail returns the end of a job's trace with colour codes removed.
func (p *Provider) LogTail(ctx context.Context, r scm.Repo, c domain.Check, lines int) string {
	text, err := p.c.Text(ctx, p.project(r, "/jobs/"+c.ID+"/trace"), 64<<10)
	if err != nil {
		return ""
	}
	return scm.Tail(scm.CleanLog(text), lines)
}

// ReviewComments returns notes in unresolved, resolvable MR discussions
// (review threads). System notes and resolved threads are skipped.
func (p *Provider) ReviewComments(ctx context.Context, r scm.Repo, iid int) ([]domain.ReviewComment, error) {
	var discussions []struct {
		ID         string `json:"id"`
		Individual bool   `json:"individual_note"`
		Notes      []struct {
			ID         int64  `json:"id"`
			Body       string `json:"body"`
			System     bool   `json:"system"`
			Resolvable bool   `json:"resolvable"`
			Resolved   bool   `json:"resolved"`
			Author     struct {
				Username string `json:"username"`
			} `json:"author"`
			Position *struct {
				NewPath string `json:"new_path"`
				NewLine int    `json:"new_line"`
			} `json:"position"`
		} `json:"notes"`
	}
	if err := p.c.JSON(ctx, "GET", p.project(r, fmt.Sprintf("/merge_requests/%d/discussions?per_page=100", iid)), nil, &discussions); err != nil {
		return nil, err
	}
	var out []domain.ReviewComment
	for _, d := range discussions {
		for i, n := range d.Notes {
			// Threads count until resolved; a plain comment on the MR
			// (individual_note) counts once.
			if n.System || n.Resolved || !domain.Forwardable(n.Body) || (!n.Resolvable && !d.Individual) {
				continue
			}
			c := domain.ReviewComment{ID: fmt.Sprintf("note-%d", n.ID), Author: n.Author.Username, Body: n.Body, Thread: d.ID, InReply: i > 0}
			if n.Position != nil {
				c.Path, c.Line = n.Position.NewPath, n.Position.NewLine
			}
			out = append(out, c)
		}
	}
	return out, nil
}

// Comment starts a discussion on a line of the MR's diff, or on the MR.
func (p *Provider) Comment(ctx context.Context, r scm.Repo, pr domain.PullRequest, path string, line int, body string) error {
	if path != "" && line > 0 {
		var mr glMR
		if err := p.c.JSON(ctx, "GET", p.project(r, fmt.Sprintf("/merge_requests/%d", pr.Number)), nil, &mr); err != nil {
			return err
		}
		if mr.DiffRefs != nil {
			pos := map[string]any{"position_type": "text", "base_sha": mr.DiffRefs.BaseSHA, "start_sha": mr.DiffRefs.StartSHA,
				"head_sha": mr.DiffRefs.HeadSHA, "new_path": path, "old_path": path, "new_line": line}
			err := p.c.JSON(ctx, "POST", p.project(r, fmt.Sprintf("/merge_requests/%d/discussions", pr.Number)),
				map[string]any{"body": body, "position": pos}, nil)
			var he *scm.HTTPError
			if err == nil || !errors.As(err, &he) || (he.Status != 400 && he.Status != 422) {
				return err
			}
		}
		// The line is not part of the diff: say where instead.
		body = fmt.Sprintf("**%s:%d**\n\n%s", path, line, body)
	} else if path != "" {
		body = fmt.Sprintf("**%s**\n\n%s", path, body)
	}
	return p.c.JSON(ctx, "POST", p.project(r, fmt.Sprintf("/merge_requests/%d/discussions", pr.Number)), map[string]string{"body": body}, nil)
}

// ResolveThread marks an MR discussion resolved.
func (p *Provider) ResolveThread(ctx context.Context, r scm.Repo, pr domain.PullRequest, thread string) error {
	return p.c.JSON(ctx, "PUT", p.project(r, fmt.Sprintf("/merge_requests/%d/discussions/%s?resolved=true", pr.Number, url.PathEscape(thread))), nil, nil)
}
