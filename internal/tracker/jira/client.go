// Package jira is Orbyte's Jira Cloud adapter (REST API v3, API-token auth).
package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// Config holds the site and credentials. Token is an Atlassian API token.
type Config struct {
	BaseURL string // https://your-site.atlassian.net
	Email   string
	Token   string
}

// Enabled reports whether all three settings are present.
func (c Config) Enabled() bool { return c.BaseURL != "" && c.Email != "" && c.Token != "" }

// Client calls the Jira Cloud REST API.
type Client struct {
	cfg  Config
	http *http.Client
	// MaxPages bounds pagination; the search endpoint's nextPageToken is known
	// to repeat forever on some tenants.
	MaxPages int
}

// ErrNotConfigured means Jira settings are missing.
var ErrNotConfigured = errors.New("jira is not configured: set ORBYTE_JIRA_URL, ORBYTE_JIRA_EMAIL and ORBYTE_JIRA_TOKEN")

// New validates cfg and returns a client.
func New(cfg Config, hc *http.Client) (*Client, error) {
	if !cfg.Enabled() {
		return nil, ErrNotConfigured
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("jira: invalid base URL %q", cfg.BaseURL)
	}
	if u.Scheme != "https" && !strings.HasPrefix(u.Host, "127.0.0.1") && !strings.HasPrefix(u.Host, "localhost") {
		return nil, errors.New("jira: base URL must use https")
	}
	cfg.BaseURL = strings.TrimRight(u.String(), "/")
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	return &Client{cfg: cfg, http: hc, MaxPages: 10}, nil
}

// APIError is a non-2xx response from Jira.
type APIError struct {
	Status   int
	Messages []string
}

func (e *APIError) Error() string {
	msg := strings.Join(e.Messages, "; ")
	switch e.Status {
	case http.StatusUnauthorized:
		return "jira: authentication failed (check the email and API token in Settings › Jira)"
	case http.StatusNotFound:
		if msg == "" {
			msg = "not found or no permission"
		}
		return "jira: " + msg
	}
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("jira: HTTP %d: %s", e.Status, msg)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.cfg.Email, c.cfg.Token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("jira: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			ErrorMessages []string          `json:"errorMessages"`
			Errors        map[string]string `json:"errors"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		msgs := e.ErrorMessages
		for k, v := range e.Errors {
			msgs = append(msgs, k+": "+v)
		}
		return &APIError{Status: resp.StatusCode, Messages: msgs}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

var issueFields = []string{"summary", "description", "status", "issuetype", "priority", "labels"}

type rawIssue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary     string          `json:"summary"`
		Description json.RawMessage `json:"description"`
		Status      struct {
			Name     string `json:"name"`
			Category struct {
				Key string `json:"key"`
			} `json:"statusCategory"`
		} `json:"status"`
		IssueType struct{ Name string }  `json:"issuetype"`
		Priority  *struct{ Name string } `json:"priority"`
		Labels    []string               `json:"labels"`
	} `json:"fields"`
}

func (c *Client) normalize(r rawIssue) domain.Issue {
	i := domain.Issue{
		Key: r.Key, Summary: r.Fields.Summary, Description: ADFToText(r.Fields.Description),
		Status: r.Fields.Status.Name, StatusGroup: r.Fields.Status.Category.Key,
		Type: r.Fields.IssueType.Name, Labels: r.Fields.Labels,
		URL: c.cfg.BaseURL + "/browse/" + r.Key,
	}
	if r.Fields.Priority != nil {
		i.Priority = r.Fields.Priority.Name
	}
	return i
}

// Search runs a JQL query and returns up to max issues.
func (c *Client) Search(ctx context.Context, jql string, max int) ([]domain.Issue, error) {
	if max <= 0 {
		max = 50
	}
	var out []domain.Issue
	seenTokens := map[string]bool{}
	seenKeys := map[string]bool{}
	token := ""
	for page := 0; page < c.MaxPages && len(out) < max; page++ {
		req := map[string]any{"jql": jql, "fields": issueFields, "maxResults": min(100, max-len(out))}
		if token != "" {
			req["nextPageToken"] = token
		}
		var resp struct {
			Issues        []rawIssue `json:"issues"`
			NextPageToken string     `json:"nextPageToken"`
			IsLast        *bool      `json:"isLast"`
		}
		if err := c.do(ctx, "POST", "/rest/api/3/search/jql", req, &resp); err != nil {
			return nil, err
		}
		added := 0
		for _, r := range resp.Issues {
			if seenKeys[r.Key] {
				continue
			}
			seenKeys[r.Key] = true
			out = append(out, c.normalize(r))
			added++
		}
		last := resp.IsLast != nil && *resp.IsLast
		if last || resp.NextPageToken == "" || seenTokens[resp.NextPageToken] || added == 0 {
			break
		}
		seenTokens[resp.NextPageToken] = true
		token = resp.NextPageToken
	}
	if len(out) > max {
		out = out[:max]
	}
	return out, nil
}

// Get fetches one issue by key.
func (c *Client) Get(ctx context.Context, key string) (domain.Issue, error) {
	var r rawIssue
	path := "/rest/api/3/issue/" + url.PathEscape(strings.ToUpper(strings.TrimSpace(key))) + "?fields=" + strings.Join(issueFields, ",")
	if err := c.do(ctx, "GET", path, nil, &r); err != nil {
		return domain.Issue{}, err
	}
	return c.normalize(r), nil
}

// Myself checks the site, email and token by asking Jira who they belong to.
func (c *Client) Myself(ctx context.Context) (string, error) {
	var me struct {
		DisplayName  string `json:"displayName"`
		EmailAddress string `json:"emailAddress"`
	}
	if err := c.do(ctx, "GET", "/rest/api/3/myself", nil, &me); err != nil {
		return "", err
	}
	if me.DisplayName == "" {
		return me.EmailAddress, nil
	}
	return me.DisplayName, nil
}

// Comment adds a plain-text comment to an issue.
func (c *Client) Comment(ctx context.Context, key, text string) error {
	return c.do(ctx, "POST", "/rest/api/3/issue/"+url.PathEscape(key)+"/comment", map[string]any{"body": TextToADF(text)}, nil)
}

// Transition moves an issue to the status named to (case-insensitive), using
// whichever workflow transition leads there. It is a no-op if already there.
func (c *Client) Transition(ctx context.Context, key, to string) error {
	var resp struct {
		Transitions []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			To   struct {
				Name string `json:"name"`
			} `json:"to"`
		} `json:"transitions"`
	}
	if err := c.do(ctx, "GET", "/rest/api/3/issue/"+url.PathEscape(key)+"/transitions", nil, &resp); err != nil {
		return err
	}
	var names []string
	for _, t := range resp.Transitions {
		if strings.EqualFold(t.To.Name, to) || strings.EqualFold(t.Name, to) {
			return c.do(ctx, "POST", "/rest/api/3/issue/"+url.PathEscape(key)+"/transitions",
				map[string]any{"transition": map[string]string{"id": t.ID}}, nil)
		}
		names = append(names, t.To.Name)
	}
	issue, err := c.Get(ctx, key)
	if err == nil && strings.EqualFold(issue.Status, to) {
		return nil
	}
	return fmt.Errorf("jira: %s cannot move to %q from here (available: %s)", key, to, strings.Join(names, ", "))
}

// Comments returns an issue's newest comments (up to 50), oldest first.
func (c *Client) Comments(ctx context.Context, key string) ([]domain.IssueComment, error) {
	var resp struct {
		Comments []struct {
			ID     string `json:"id"`
			Author struct {
				DisplayName string `json:"displayName"`
			} `json:"author"`
			Body    json.RawMessage `json:"body"`
			Created string          `json:"created"`
		} `json:"comments"`
	}
	path := "/rest/api/3/issue/" + url.PathEscape(key) + "/comment?orderBy=-created&maxResults=50"
	if err := c.do(ctx, "GET", path, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]domain.IssueComment, 0, len(resp.Comments))
	for i := len(resp.Comments) - 1; i >= 0; i-- {
		r := resp.Comments[i]
		at, _ := time.Parse("2006-01-02T15:04:05.000-0700", r.Created)
		out = append(out, domain.IssueComment{ID: r.ID, Author: r.Author.DisplayName, Text: ADFToText(r.Body), At: at})
	}
	return out, nil
}
