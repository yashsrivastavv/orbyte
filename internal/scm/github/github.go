// Package github is ORBYTE's GitHub adapter (REST API; GitHub Enterprise via APIURL).
package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/scm"
)

// Config for GitHub. APIURL defaults to https://api.github.com; for GitHub
// Enterprise use https://ghe.example.com/api/v3.
type Config struct {
	APIURL string
	Token  string
}

// Provider implements scm.Provider for GitHub.
type Provider struct {
	api  string
	host string
	c    scm.Client
}

// New returns a GitHub provider, or an error if no token is set.
func New(cfg Config, hc *http.Client) (*Provider, error) {
	if cfg.Token == "" {
		return nil, errors.New("github: no token (set ORBYTE_GITHUB_TOKEN or GH_TOKEN)")
	}
	api := strings.TrimRight(cfg.APIURL, "/")
	if api == "" {
		api = "https://api.github.com"
	}
	u, err := url.Parse(api)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("github: invalid API URL %q", cfg.APIURL)
	}
	host := strings.ToLower(u.Hostname())
	if host == "api.github.com" {
		host = "github.com"
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Provider{api: api, host: host, c: scm.Client{HTTP: hc, Host: "github", Headers: map[string]string{
		"Authorization":        "Bearer " + cfg.Token,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}}}, nil
}

func (p *Provider) Name() string             { return "github" }
func (p *Provider) Handles(host string) bool { return strings.EqualFold(host, p.host) }

func (p *Provider) repoURL(r scm.Repo, rest string) string {
	return p.api + "/repos/" + r.Path + rest
}

type ghPR struct {
	Number   int        `json:"number"`
	HTMLURL  string     `json:"html_url"`
	Title    string     `json:"title"`
	State    string     `json:"state"`
	Draft    bool       `json:"draft"`
	MergedAt *time.Time `json:"merged_at"`
	// MergeableState "dirty" means merge conflicts with the base branch.
	MergeableState string `json:"mergeable_state"`
	Head           struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

func (g ghPR) domain() domain.PullRequest {
	pr := domain.PullRequest{Provider: "github", Number: g.Number, URL: g.HTMLURL, Title: g.Title, Draft: g.Draft, HeadSHA: g.Head.SHA, State: domain.PROpen, CI: domain.CINone,
		Conflict: g.MergeableState == "dirty"}
	switch {
	case g.MergedAt != nil:
		pr.State = domain.PRMerged
	case g.State == "closed":
		pr.State = domain.PRClosed
	}
	return pr
}

// FindPR looks up the newest PR whose head is branch.
func (p *Provider) FindPR(ctx context.Context, r scm.Repo, branch string) (domain.PullRequest, error) {
	owner := strings.SplitN(r.Path, "/", 2)[0]
	q := url.Values{"head": {owner + ":" + branch}, "state": {"all"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {"1"}}
	var prs []ghPR
	if err := p.c.JSON(ctx, "GET", p.repoURL(r, "/pulls?"+q.Encode()), nil, &prs); err != nil {
		return domain.PullRequest{}, err
	}
	if len(prs) == 0 {
		return domain.PullRequest{}, scm.ErrNoPR
	}
	return p.Observe(ctx, r, prs[0].Number)
}

// OpenPR creates a PR, or returns the open one for the same branch.
func (p *Provider) OpenPR(ctx context.Context, r scm.Repo, req scm.OpenRequest) (domain.PullRequest, error) {
	if existing, err := p.FindPR(ctx, r, req.Head); err == nil && existing.State == domain.PROpen {
		return existing, nil
	} else if err != nil && !errors.Is(err, scm.ErrNoPR) {
		return domain.PullRequest{}, err
	}
	var created ghPR
	body := map[string]any{"title": req.Title, "head": req.Head, "base": req.Base, "body": req.Body, "draft": req.Draft}
	if err := p.c.JSON(ctx, "POST", p.repoURL(r, "/pulls"), body, &created); err != nil {
		return domain.PullRequest{}, err
	}
	return p.Observe(ctx, r, created.Number)
}

// Observe refreshes the PR and the check runs on its head commit.
func (p *Provider) Observe(ctx context.Context, r scm.Repo, number int) (domain.PullRequest, error) {
	var g ghPR
	if err := p.c.JSON(ctx, "GET", p.repoURL(r, fmt.Sprintf("/pulls/%d", number)), nil, &g); err != nil {
		return domain.PullRequest{}, err
	}
	pr := g.domain()
	pr.ObservedAt = time.Now()
	if pr.HeadSHA == "" {
		return pr, nil
	}
	var runs struct {
		CheckRuns []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
		} `json:"check_runs"`
	}
	if err := p.c.JSON(ctx, "GET", p.repoURL(r, "/commits/"+pr.HeadSHA+"/check-runs?per_page=100"), nil, &runs); err != nil {
		return domain.PullRequest{}, err
	}
	for _, cr := range runs.CheckRuns {
		status := cr.Status
		if cr.Status == "completed" {
			status = cr.Conclusion
		}
		pr.Checks = append(pr.Checks, domain.Check{
			ID: fmt.Sprint(cr.ID), Name: cr.Name, Status: status, URL: cr.HTMLURL,
			// A cancelled check is not a code failure; there is nothing to fix.
			Failed: cr.Status == "completed" && (cr.Conclusion == "failure" || cr.Conclusion == "timed_out"),
		})
	}
	pr.CI = scm.Summarize(pr.Checks, func(c domain.Check) bool {
		return c.Status == "queued" || c.Status == "in_progress" || c.Status == "pending" || c.Status == "waiting"
	})
	return pr, nil
}

// LogTail returns the end of a GitHub Actions job log. Checks from other
// apps have no log here and return "".
func (p *Provider) LogTail(ctx context.Context, r scm.Repo, c domain.Check, lines int) string {
	text, err := p.c.Text(ctx, p.repoURL(r, "/actions/jobs/"+c.ID+"/logs"), 64<<10)
	if err != nil {
		return ""
	}
	return scm.Tail(scm.CleanLog(text), lines)
}

// ReviewComments returns inline review comments and the bodies of reviews
// ReviewComments returns what still needs the agent: comments in unresolved
// review threads (from GraphQL, which knows about resolution), review
// summaries, and Conversation comments. Bots and ORBYTE's own replies and
// summaries are left out.
func (p *Provider) ReviewComments(ctx context.Context, r scm.Repo, number int) ([]domain.ReviewComment, error) {
	threads, err := p.threads(ctx, r, number)
	if err != nil {
		return nil, err
	}
	var reviews []struct {
		ID      int64                        `json:"id"`
		Body    string                       `json:"body"`
		State   string                       `json:"state"`
		HTMLURL string                       `json:"html_url"`
		User    struct{ Login, Type string } `json:"user"`
	}
	if err := p.c.JSON(ctx, "GET", p.repoURL(r, fmt.Sprintf("/pulls/%d/reviews?per_page=100", number)), nil, &reviews); err != nil {
		return nil, err
	}
	// Comments in the PR's Conversation tab are issue comments on GitHub.
	var talk []struct {
		ID      int64                        `json:"id"`
		Body    string                       `json:"body"`
		HTMLURL string                       `json:"html_url"`
		User    struct{ Login, Type string } `json:"user"`
	}
	if err := p.c.JSON(ctx, "GET", p.repoURL(r, fmt.Sprintf("/issues/%d/comments?per_page=100", number)), nil, &talk); err != nil {
		return nil, err
	}
	var out []domain.ReviewComment
	for _, rv := range reviews {
		if !domain.Forwardable(rv.Body) || rv.User.Type == "Bot" || (rv.State != "CHANGES_REQUESTED" && rv.State != "COMMENTED") {
			continue
		}
		out = append(out, domain.ReviewComment{ID: fmt.Sprintf("review-%d", rv.ID), Author: rv.User.Login, Body: rv.Body, URL: rv.HTMLURL})
	}
	for _, c := range talk {
		if !domain.Forwardable(c.Body) || c.User.Type == "Bot" {
			continue
		}
		out = append(out, domain.ReviewComment{ID: fmt.Sprintf("issuecomment-%d", c.ID), Author: c.User.Login, Body: c.Body, URL: c.HTMLURL})
	}
	return append(out, threads...), nil
}

type gqlThreads struct {
	Data struct {
		Repository struct {
			PullRequest struct {
				ReviewThreads struct {
					Nodes []struct {
						ID         string `json:"id"`
						IsResolved bool   `json:"isResolved"`
						Path       string `json:"path"`
						Line       int    `json:"line"`
						Comments   struct {
							Nodes []struct {
								DatabaseID int64  `json:"databaseId"`
								Body       string `json:"body"`
								URL        string `json:"url"`
								Author     struct {
									Login    string `json:"login"`
									Typename string `json:"__typename"`
								} `json:"author"`
							} `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

const threadsQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(first:100){nodes{id isResolved path line comments(first:50){nodes{databaseId body url author{login __typename}}}}}}}}`

func (p *Provider) threads(ctx context.Context, r scm.Repo, number int) ([]domain.ReviewComment, error) {
	owner, name, ok := strings.Cut(r.Path, "/")
	if !ok {
		return nil, fmt.Errorf("github: bad repository path %q", r.Path)
	}
	var res gqlThreads
	if err := p.graphql(ctx, threadsQuery, map[string]any{"owner": owner, "name": name, "number": number}, &res); err != nil {
		return nil, err
	}
	if len(res.Errors) > 0 {
		return nil, fmt.Errorf("github graphql: %s", res.Errors[0].Message)
	}
	var out []domain.ReviewComment
	for _, t := range res.Data.Repository.PullRequest.ReviewThreads.Nodes {
		if t.IsResolved {
			continue
		}
		for _, c := range t.Comments.Nodes {
			if !domain.Forwardable(c.Body) || c.Author.Typename == "Bot" {
				continue
			}
			out = append(out, domain.ReviewComment{ID: fmt.Sprintf("comment-%d", c.DatabaseID), Author: c.Author.Login, Body: c.Body,
				Path: t.Path, Line: t.Line, URL: c.URL, Thread: t.ID})
		}
	}
	return out, nil
}

// graphqlURL is api.github.com/graphql, or <host>/api/graphql on Enterprise.
func (p *Provider) graphqlURL() string {
	if strings.HasSuffix(p.api, "/api/v3") {
		return strings.TrimSuffix(p.api, "/v3") + "/graphql"
	}
	return p.api + "/graphql"
}

func (p *Provider) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	return p.c.JSON(ctx, "POST", p.graphqlURL(), map[string]any{"query": query, "variables": vars}, out)
}

// Resolve marks a review thread resolved.
func (p *Provider) Resolve(ctx context.Context, r scm.Repo, number int, c domain.ReviewComment) error {
	if c.Thread == "" {
		return nil
	}
	var res struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	const m = `mutation($id:ID!){resolveReviewThread(input:{threadId:$id}){thread{isResolved}}}`
	if err := p.graphql(ctx, m, map[string]any{"id": c.Thread}, &res); err != nil {
		return err
	}
	if len(res.Errors) > 0 {
		return fmt.Errorf("github: resolve thread: %s", res.Errors[0].Message)
	}
	return nil
}

// Comment posts on a line of the PR's diff, or on the PR as a whole.
func (p *Provider) Comment(ctx context.Context, r scm.Repo, pr domain.PullRequest, path string, line int, body string) error {
	if path != "" && line > 0 && pr.HeadSHA != "" {
		err := p.c.JSON(ctx, "POST", p.repoURL(r, fmt.Sprintf("/pulls/%d/comments", pr.Number)),
			map[string]any{"body": body, "commit_id": pr.HeadSHA, "path": path, "line": line, "side": "RIGHT"}, nil)
		var he *scm.HTTPError
		if err == nil || !errors.As(err, &he) || he.Status != 422 {
			return err
		}
		// The line is not part of the diff: say where instead.
		body = fmt.Sprintf("**%s:%d**\n\n%s", path, line, body)
	} else if path != "" {
		body = fmt.Sprintf("**%s**\n\n%s", path, body)
	}
	return p.c.JSON(ctx, "POST", p.repoURL(r, fmt.Sprintf("/issues/%d/comments", pr.Number)), map[string]string{"body": body}, nil)
}

// Reply answers a line comment in its thread; anything else gets a new
// comment in the Conversation tab that mentions the author.
func (p *Provider) Reply(ctx context.Context, r scm.Repo, number int, to domain.ReviewComment, body string) error {
	if id, ok := strings.CutPrefix(to.ID, "comment-"); ok {
		return p.c.JSON(ctx, "POST", p.repoURL(r, fmt.Sprintf("/pulls/%d/comments/%s/replies", number, id)), map[string]string{"body": body}, nil)
	}
	if to.Author != "" {
		body = "@" + to.Author + " " + body
	}
	return p.c.JSON(ctx, "POST", p.repoURL(r, fmt.Sprintf("/issues/%d/comments", number)), map[string]string{"body": body}, nil)
}
