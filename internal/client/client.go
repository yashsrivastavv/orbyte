// Package client is the thin HTTP client the CLI and hooks use.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/repos"
	"github.com/yashsrivastavv/orbyte/internal/session"
)

// Client talks to a running Orbyte daemon.
type Client struct {
	Base string
	HTTP *http.Client
}

// New returns a client for addr (host:port).
func New(addr string, timeout time.Duration) Client {
	return Client{Base: "http://" + addr, HTTP: &http.Client{Timeout: timeout}}
}

// ErrDaemonDown means nothing answered on the daemon address.
var ErrDaemonDown = errors.New("the Orbyte daemon is not running; start it with `orbyte start`")

func (c Client) do(ctx context.Context, method, path string, in, out any) error {
	var body *bytes.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	if in != nil || method != "GET" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return ErrDaemonDown
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		var e struct{ Error string }
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return errors.New(e.Error)
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func esc(ref string) string { return url.PathEscape(ref) }

// Health checks the daemon.
func (c Client) Health(ctx context.Context) (map[string]string, error) {
	var out map[string]string
	return out, c.do(ctx, "GET", "/api/v1/health", nil, &out)
}

// List returns all sessions.
func (c Client) List(ctx context.Context) ([]daemon.SessionDTO, error) {
	var out []daemon.SessionDTO
	return out, c.do(ctx, "GET", "/api/v1/sessions", nil, &out)
}

// Get returns one session by id or name.
func (c Client) Get(ctx context.Context, ref string) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "GET", "/api/v1/sessions/"+esc(ref), nil, &out)
}

// SpawnRequest mirrors the daemon's spawn body.
type SpawnRequest struct {
	Repo    string `json:"repo"`
	Prompt  string `json:"prompt"`
	Role    string `json:"role,omitempty"`
	Name    string `json:"name,omitempty"`
	Mission string `json:"mission,omitempty"`
	From    string `json:"from,omitempty"`
	Force   bool   `json:"force,omitempty"`
	Target  string `json:"target,omitempty"`
	Model   string `json:"model,omitempty"` // who started it; set from ORBYTE_AGENT_NAME inside a crew session
	Issue   string `json:"issue,omitempty"` // Jira key; the daemon builds the prompt
	Agent   string `json:"agent,omitempty"` // claude, codex, antigravity, gemini, opencode, copilot, grok; empty uses Settings
}

// JiraIssues lists tickets for jql (empty: the daemon's default JQL).
func (c Client) JiraIssues(ctx context.Context, jql string) (string, []domain.Issue, error) {
	var out struct {
		JQL    string         `json:"jql"`
		Issues []domain.Issue `json:"issues"`
	}
	path := "/api/v1/jira/issues"
	if jql != "" {
		path += "?jql=" + url.QueryEscape(jql)
	}
	err := c.do(ctx, "GET", path, nil, &out)
	return out.JQL, out.Issues, err
}

// Spawn starts a crew member.
func (c Client) Spawn(ctx context.Context, req SpawnRequest) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	if req.From == "" {
		req.From = os.Getenv("ORBYTE_AGENT_NAME")
	}
	return out, c.do(ctx, "POST", "/api/v1/sessions", req, &out)
}

// Rename changes a crew member's name.
func (c Client) Rename(ctx context.Context, ref, name string) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "PATCH", "/api/v1/sessions/"+esc(ref), map[string]string{"name": name}, &out)
}

// Send types a message into a crew member's terminal.
func (c Client) Send(ctx context.Context, ref, msg string) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/send", map[string]string{"message": msg, "from": os.Getenv("ORBYTE_AGENT_NAME")}, &out)
}

// PRComments lists the open comments on an agent's PR/MR.
func (c Client) PRComments(ctx context.Context, ref string) (daemon.SessionDTO, []domain.PRComment, error) {
	var out struct {
		Session  daemon.SessionDTO  `json:"session"`
		Comments []domain.PRComment `json:"comments"`
	}
	err := c.do(ctx, "GET", "/api/v1/sessions/"+esc(ref)+"/pr/comments", nil, &out)
	return out.Session, out.Comments, err
}

// CommentResponse is the daemon's answer to a PR comment.
type CommentResponse struct {
	Session daemon.SessionDTO `json:"session"`
	Note    string            `json:"note"`
}

// CommentPR leaves a comment on a Dev agent's PR/MR as the agent running
// this command (ORBYTE_AGENT_NAME), or as the user.
func (c Client) CommentPR(ctx context.Context, devRef, path string, line int, body string, summary bool) (CommentResponse, error) {
	var out CommentResponse
	req := map[string]any{"from": os.Getenv("ORBYTE_AGENT_NAME"), "path": path, "line": line, "body": body, "summary": summary}
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(devRef)+"/pr/comment", req, &out)
}

// SetModel restarts an agent on another model, keeping its conversation.
func (c Client) SetModel(ctx context.Context, ref, model string, force bool) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/model", map[string]any{"model": model, "force": force}, &out)
}

// Keys answers a permission or choice menu (1, 2, 3, Escape, Enter).
func (c Client) Keys(ctx context.Context, ref, key string) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/keys", map[string]string{"key": key}, &out)
}

// Restart restarts an agent's CLI with its conversation kept. force stops a
// step in progress.
func (c Client) Restart(ctx context.Context, ref string, force bool) (domain.Session, error) {
	var out domain.Session
	err := c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/restart", map[string]bool{"force": force}, &out)
	return out, err
}

// Answer answers the menu on an agent's screen: allow, always, deny or an
// option's number. It fails when the agent is not asking anything.
func (c Client) Answer(ctx context.Context, ref, choice string) error {
	return c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/answer", map[string]string{"choice": choice}, nil)
}

// KillResponse mirrors the daemon's kill response.
type KillResponse struct {
	Session         daemon.SessionDTO `json:"session"`
	WorktreeRemoved bool              `json:"worktreeRemoved"`
	Note            string            `json:"note"`
}

// Kill stops a crew member.
func (c Client) Kill(ctx context.Context, ref string, removeWorktree bool) (KillResponse, error) {
	var out KillResponse
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/kill", map[string]bool{"removeWorktree": removeWorktree}, &out)
}

// Archive hides (true) or restores (false) an agent; a running one is stopped.
func (c Client) Archive(ctx context.Context, ref string, archived bool) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/archive", map[string]bool{"archived": archived}, &out)
}

// Delete removes an agent and its history for good.
func (c Client) Delete(ctx context.Context, ref string, removeWorktree bool) (session.DeleteResult, error) {
	var out session.DeleteResult
	return out, c.do(ctx, "DELETE", "/api/v1/sessions/"+esc(ref), map[string]bool{"removeWorktree": removeWorktree}, &out)
}

// OpenPR pushes the session's branch and opens a PR/MR.
func (c Client) OpenPR(ctx context.Context, ref, base, title string, draft bool) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	body := map[string]any{"base": base, "title": title, "draft": draft}
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/pr", body, &out)
}

// Review starts a Review agent on a Dev agent's branch.
func (c Client) Review(ctx context.Context, devRef, name, instructions string) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(devRef)+"/review", map[string]string{"name": name, "instructions": instructions}, &out)
}

// Handoff starts a QA or Review agent on a Dev agent's branch.
func (c Client) Handoff(ctx context.Context, devRef, role, name, instructions string, fresh bool) (daemon.HandoffDTO, error) {
	var out daemon.HandoffDTO
	body := map[string]any{"role": role, "name": name, "instructions": instructions, "new": fresh}
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(devRef)+"/handoff", body, &out)
}

// Hook reports an agent hook event.
func (c Client) Hook(ctx context.Context, sessionID, agent, event string) error {
	return c.HookWithTranscript(ctx, sessionID, agent, event, "")
}

// HookWithTranscript reports a hook event with the agent's transcript path.
func (c Client) HookWithTranscript(ctx context.Context, sessionID, agent, event, transcript string) error {
	return c.HookFull(ctx, sessionID, agent, event, transcript, nil)
}

// HookFull reports a hook event with its transcript path and details.
func (c Client) HookFull(ctx context.Context, sessionID, agent, event, transcript string, detail any) error {
	body := map[string]any{"sessionId": sessionID, "agent": agent, "event": event, "transcriptPath": transcript}
	if detail != nil {
		body["detail"] = detail
	}
	return c.do(ctx, "POST", "/api/v1/hooks", body, nil)
}

// Errorf wraps an error with the command name for CLI output.
func Errorf(cmd string, err error) error { return fmt.Errorf("%s: %w", cmd, err) }

// Plans lists all plans.
func (c Client) Plans(ctx context.Context) ([]domain.Plan, error) {
	var out []domain.Plan
	return out, c.do(ctx, "GET", "/api/v1/plans", nil, &out)
}

// Plan returns one plan by key.
func (c Client) Plan(ctx context.Context, key string) (domain.Plan, error) {
	var out domain.Plan
	return out, c.do(ctx, "GET", "/api/v1/plans/"+esc(key), nil, &out)
}

// StartPlan asks Core to plan an issue or a typed task.
func (c Client) StartPlan(ctx context.Context, repo, issue, prompt string, skip []string, force bool) (domain.Plan, error) {
	var out domain.Plan
	return out, c.do(ctx, "POST", "/api/v1/plans", map[string]any{"repo": repo, "issue": issue, "prompt": prompt, "skip": skip, "force": force}, &out)
}

// Repos lists the checkouts Orbyte knows; with issue, which of them that
// ticket links to.
// CloneRepo clones a repository for Orbyte (or finds your existing checkout of it).
func (c Client) CloneRepo(ctx context.Context, url string) (repos.Local, bool, error) {
	var out struct {
		Repo   repos.Local `json:"repo"`
		Cloned bool        `json:"cloned"`
	}
	long := c // a big repository takes minutes; the daemon gives up at 15
	long.HTTP = &http.Client{Timeout: 16 * time.Minute}
	err := long.do(ctx, "POST", "/api/v1/repos/clone", map[string]string{"url": url}, &out)
	return out.Repo, out.Cloned, err
}

func (c Client) Repos(ctx context.Context, issue string) (daemon.ReposResponse, error) {
	var out daemon.ReposResponse
	return out, c.do(ctx, "GET", "/api/v1/repos?issue="+url.QueryEscape(issue), nil, &out)
}

// SubmitPlan is used by Core to propose its plan.
func (c Client) SubmitPlan(ctx context.Context, sessionID, raw string) (domain.Plan, error) {
	var out domain.Plan
	return out, c.do(ctx, "POST", "/api/v1/plans/submit", map[string]string{"sessionId": sessionID, "plan": raw}, &out)
}

// PlanAction approves, cancels or revises (with feedback) a plan.
func (c Client) PlanAction(ctx context.Context, key, action, feedback string) (domain.Plan, error) {
	var out domain.Plan
	var body any = map[string]string{}
	switch action {
	case "revise":
		body = map[string]string{"feedback": feedback}
	case "skip":
		body = map[string]string{"role": feedback}
	}
	return out, c.do(ctx, "POST", "/api/v1/plans/"+esc(key)+"/"+action, body, &out)
}

// Shutdown asks the daemon to stop.
func (c Client) Shutdown(ctx context.Context, out any) error {
	return c.do(ctx, "POST", "/api/v1/shutdown", map[string]string{}, out)
}

// StartCore starts the resident Core orchestrator (or returns the running one).
func (c Client) StartCore(ctx context.Context, fresh bool) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "POST", "/api/v1/core", map[string]bool{"fresh": fresh}, &out)
}

// Core returns the running resident Core.
func (c Client) Core(ctx context.Context) (daemon.SessionDTO, error) {
	var out daemon.SessionDTO
	return out, c.do(ctx, "GET", "/api/v1/core", nil, &out)
}

// Screen returns the recent text of an agent's terminal.
func (c Client) Screen(ctx context.Context, ref string) (string, error) {
	var out struct{ Screen string }
	err := c.do(ctx, "GET", "/api/v1/sessions/"+esc(ref)+"/screen", nil, &out)
	return out.Screen, err
}

// Chat returns an agent's conversation; rev skips an unchanged one.
// With gen and since from an earlier answer (-1 for none), it gives only what
// changed since then, or Same.
func (c Client) Chat(ctx context.Context, ref string, gen, since int64) (daemon.ChatPage, error) {
	var out daemon.ChatPage
	q := "?limit=400"
	if since >= 0 {
		q += "&gen=" + strconv.FormatInt(gen, 10) + "&since=" + strconv.FormatInt(since, 10)
	}
	return out, c.do(ctx, "GET", "/api/v1/sessions/"+esc(ref)+"/chat"+q, nil, &out)
}

// SignOff approves a finished Dev agent's changes (sending them to the
// checkers named in send) or asks it for changes.
func (c Client) SignOff(ctx context.Context, ref string, req daemon.SignOffRequest) (daemon.SignOffResult, error) {
	var out daemon.SignOffResult
	return out, c.do(ctx, "POST", "/api/v1/sessions/"+esc(ref)+"/signoff", req, &out)
}
