// Package observe polls code hosts for each session's PR/MR, records the facts,
// and routes CI failures back to the agent that owns the branch.
package observe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

// Sender types a message into an agent's terminal.
type Sender interface {
	Send(ctx context.Context, name, text string) error
}

// Observer is one pass of the PR/CI loop; the daemon calls Tick every 30 s.
type Observer struct {
	Store     store.Store
	Lifecycle lifecycle.Manager
	Router    scm.Router
	Sender    Sender
	Log       *slog.Logger
	// LogLines is how many lines of each failed job's log go to the agent.
	LogLines int
	// MaxChecks caps how many failed checks one message includes.
	MaxChecks int
	// OnNewPR runs once when a session's PR is first seen (e.g. comment on Jira).
	OnNewPR func(ctx context.Context, s domain.Session, pr domain.PullRequest)

	mu    sync.Mutex
	watch map[domain.SessionID]Watch
}

// Watch is what the observer knows about one session beyond its stored facts.
type Watch struct {
	// Problem says why ORBYTE cannot watch the PR, e.g. no GitHub login.
	Problem string `json:"problem,omitempty"`
	// Held says what feedback is waiting because the agent is busy with you.
	Held string `json:"held,omitempty"`
}

// Watch returns the observer's notes on a session.
func (o *Observer) Watch(id domain.SessionID) Watch {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.watch[id]
}

func (o *Observer) note(id domain.SessionID, f func(*Watch)) Watch {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.watch == nil {
		o.watch = map[domain.SessionID]Watch{}
	}
	w := o.watch[id]
	old := w
	f(&w)
	if w == (Watch{}) {
		delete(o.watch, id)
	} else {
		o.watch[id] = w
	}
	return old
}

// Problem turns an observe error into a sentence a person can act on.
func Problem(err error) string {
	var he *scm.HTTPError
	switch {
	case err == nil:
		return ""
	case strings.Contains(err.Error(), "no code host configured"):
		return "No code host login: run `gh auth login` (or set GH_TOKEN / ORBYTE_GITLAB_TOKEN), then restart ORBYTE"
	case errors.As(err, &he) && (he.Status == 401):
		return "The " + he.Host + " token was rejected (401): log in again, then restart ORBYTE"
	case errors.As(err, &he) && (he.Status == 403 || he.Status == 429):
		return "The " + he.Host + " API refused or rate-limited ORBYTE (" + strconv.Itoa(he.Status) + "); it will retry"
	case errors.As(err, &he) && he.Status == 404:
		return "The " + he.Host + " token cannot see this repository (404): check its scopes"
	}
	return err.Error()
}

// Tick observes every session that has a branch on a known code host.
func (o *Observer) Tick(ctx context.Context) {
	all, err := o.Store.List(ctx)
	if err != nil {
		o.Log.Warn("observe: list sessions", "err", err)
		return
	}
	for _, s := range all {
		err := o.observe(ctx, s)
		problem := Problem(err)
		if old := o.note(s.ID, func(w *Watch) { w.Problem = problem }); problem != "" && old.Problem != problem {
			o.Log.Warn("cannot watch PR", "session", s.ID, "name", s.Name, "problem", problem, "err", err)
		}
	}
}

func (o *Observer) observe(ctx context.Context, s domain.Session) error {
	if s.RemoteURL == "" || s.Branch == "" {
		return nil
	}
	settled := s.PR != nil && s.PR.State != domain.PROpen
	if settled || (s.Terminated && s.PR == nil) {
		return nil // merged/closed PRs and finished sessions without a PR need no polling
	}
	repo, err := scm.ParseRemote(s.RemoteURL)
	if err != nil {
		return err
	}
	prov, err := o.Router.For(repo)
	if err != nil {
		return err
	}
	var pr domain.PullRequest
	if s.PR == nil {
		pr, err = prov.FindPR(ctx, repo, s.Branch)
		if errors.Is(err, scm.ErrNoPR) {
			return nil
		}
	} else {
		pr, err = prov.Observe(ctx, repo, s.PR.Number)
	}
	if err != nil {
		return err
	}
	isNew := s.PR == nil
	if s, err = o.Lifecycle.ApplyPR(ctx, s.ID, pr); err != nil {
		return err
	}
	if isNew && o.OnNewPR != nil {
		o.OnNewPR(ctx, s, pr)
	}
	if err := o.react(ctx, s, prov, repo, pr); err != nil {
		return err
	}
	if s, err = o.Store.Get(ctx, s.ID); err != nil {
		return err
	}
	if err := o.reactConflict(ctx, s, pr); err != nil {
		return err
	}
	return o.reactReviews(ctx, s, prov, repo, pr)
}

// free reports whether automation may type into the agent right now.
func free(s domain.Session) bool {
	return !s.Terminated && s.Activity != domain.ActivityExited && !s.Activity.NeedsInput()
}

// reactConflict tells the agent to rebase, once per head commit.
func (o *Observer) reactConflict(ctx context.Context, s domain.Session, pr domain.PullRequest) error {
	if !pr.Conflict || pr.State != domain.PROpen || s.LastConflict == pr.HeadSHA || !free(s) {
		return nil
	}
	if err := o.Sender.Send(ctx, s.Runtime, FormatConflict(pr)); err != nil {
		return fmt.Errorf("send conflict to %s: %w", s.Name, err)
	}
	o.Log.Info("sent merge conflict", "session", s.ID, "name", s.Name, "pr", pr.URL)
	return o.Lifecycle.RecordConflict(ctx, s.ID, pr.HeadSHA)
}

// reactReviews forwards PR comments the agent has not seen yet, one batch at
// a time and only between steps, so a comment is never lost among other
// messages. A comment still without a reply after the agent's next turn gets
// one reminder.
func (o *Observer) reactReviews(ctx context.Context, s domain.Session, prov scm.Provider, repo scm.Repo, pr domain.PullRequest) error {
	if pr.State != domain.PROpen || s.Terminated {
		o.note(s.ID, func(w *Watch) { w.Held = "" })
		return nil
	}
	comments, err := prov.ReviewComments(ctx, repo, pr.Number)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, id := range s.SeenComments {
		seen[id] = true
	}
	tracked := map[string]bool{}
	for _, c := range s.Comments {
		tracked[c.ID] = true
	}
	var fresh, legacy []domain.ReviewComment
	for _, c := range comments {
		switch {
		case !seen[c.ID]:
			fresh = append(fresh, c)
		case !tracked[c.ID]:
			legacy = append(legacy, c)
		}
	}
	if len(legacy) > 0 {
		if err := o.Lifecycle.AdoptComments(ctx, s.ID, legacy); err != nil {
			return err
		}
		if s, err = o.Store.Get(ctx, s.ID); err != nil {
			return err
		}
	}
	if len(fresh) > 0 {
		// Like a person leaving comments: each one goes to the agent as it
		// is posted, even mid-step (Claude Code queues it for the next turn),
		// except while the agent is waiting on you or still starting.
		if !free(s) || s.Activity == domain.ActivityStarting {
			why := "has started"
			if s.Activity.NeedsInput() {
				why = "has its answer from you"
			}
			held := fmt.Sprintf("%d new comment(s) on %s #%d are waiting. ORBYTE sends them once %s %s.", len(fresh), kindOf(pr), pr.Number, s.Name, why)
			if old := o.note(s.ID, func(w *Watch) { w.Held = held }); old.Held != held {
				o.Log.Info("review comments held", "session", s.ID, "name", s.Name, "count", len(fresh), "activity", s.Activity)
			}
			return nil
		}
		o.note(s.ID, func(w *Watch) { w.Held = "" })
		for _, c := range fresh {
			if err := o.Sender.Send(ctx, s.Runtime, FormatReview(pr, []domain.ReviewComment{c})); err != nil {
				return fmt.Errorf("send comment to %s: %w", s.Name, err)
			}
			if err := o.Lifecycle.TrackComments(ctx, s.ID, []domain.ReviewComment{c}, true); err != nil {
				return err
			}
		}
		o.Log.Info("sent PR comments", "session", s.ID, "name", s.Name, "count", len(fresh))
		return nil
	}
	o.note(s.ID, func(w *Watch) { w.Held = "" })

	open := map[string]bool{}
	for _, c := range comments {
		open[c.ID] = true
	}
	var due []domain.PRComment
	var ids []string
	for _, c := range s.Comments {
		if open[c.ID] && !c.SentAt.IsZero() && c.RepliedAt == nil && !c.Reminded && s.Turns > c.SentTurn {
			due = append(due, c)
			ids = append(ids, c.ID)
		}
	}
	if len(due) == 0 || !between(s) {
		return nil
	}
	if len(due) > 10 {
		due, ids = due[len(due)-10:], ids[len(ids)-10:]
	}
	if err := o.Sender.Send(ctx, s.Runtime, FormatReminder(pr, due)); err != nil {
		return fmt.Errorf("remind %s: %w", s.Name, err)
	}
	o.Log.Info("reminded about unanswered comments", "session", s.ID, "name", s.Name, "count", len(due))
	return o.Lifecycle.MarkReminded(ctx, s.ID, ids)
}

// between reports whether the agent is idle between turns: the moment a
// message becomes its own next turn instead of being mixed into a running one.
func between(s domain.Session) bool {
	return free(s) && s.Activity == domain.ActivityIdle
}

// FormatReminder asks the agent to answer comments it has not replied to.
func FormatReminder(pr domain.PullRequest, cs []domain.PRComment) string {
	var b strings.Builder
	fmt.Fprintf(&b, "These comments on your %s #%d (%s) still have no reply on the %s:\n", kindOf(pr), pr.Number, pr.URL, kindOf(pr))
	for i, c := range cs {
		where := ""
		if w := c.Where(); w != "" {
			where = " on " + w
		}
		body := c.Text()
		if len(body) > 600 {
			body = body[:600] + " [...]"
		}
		fmt.Fprintf(&b, "\n%d. [%s] %s%s:\n%s\n", i+1, c.ID, c.From(), where, body)
	}
	b.WriteString("\nIf a comment asks for a change you have not made, make it, run the tests, commit and push, then reply and resolve with:\n  orbyte pr reply <id> \"Fixed in <commit>: <what changed>\" --resolve\n" +
		"Answer a question with orbyte pr reply <id> \"...\" and leave it open. If you already handled one, reply saying how. Use the id in [brackets] exactly; orbyte pr comments lists them. " +
		"If orbyte pr reply fails, show the error to the user; do not post with gh or glab.")
	return b.String()
}

// react sends a failing-CI message to the agent, once per failure signature,
// and never to a session that is finished or waiting on the user.
func (o *Observer) react(ctx context.Context, s domain.Session, prov scm.Provider, repo scm.Repo, pr domain.PullRequest) error {
	sig := pr.CIFailureSignature()
	if sig == "" || sig == s.LastNudge || pr.State != domain.PROpen {
		return nil
	}
	if !free(s) {
		return nil
	}
	lines, maxChecks := o.LogLines, o.MaxChecks
	if lines <= 0 {
		lines = 60
	}
	if maxChecks <= 0 {
		maxChecks = 3
	}
	failed := pr.FailedChecks()
	if len(failed) > maxChecks {
		failed = failed[:maxChecks]
	}
	for i := range failed {
		failed[i].LogTail = prov.LogTail(ctx, repo, failed[i], lines)
	}
	if err := o.Sender.Send(ctx, s.Runtime, FormatCIFailure(pr, failed, len(pr.FailedChecks()))); err != nil {
		return fmt.Errorf("send CI failure to %s: %w", s.Name, err)
	}
	o.Log.Info("sent CI failure", "session", s.ID, "name", s.Name, "pr", pr.URL)
	return o.Lifecycle.RecordNudge(ctx, s.ID, sig)
}

// FormatCIFailure is the message an agent receives when CI fails on its PR.
func FormatCIFailure(pr domain.PullRequest, failed []domain.Check, total int) string {
	kind := "PR"
	if pr.Provider == "gitlab" {
		kind = "MR"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CI is failing on your %s #%d (%s).\n", kind, pr.Number, pr.URL)
	for _, c := range failed {
		fmt.Fprintf(&b, "\nFailed: %s", c.Name)
		if c.URL != "" {
			fmt.Fprintf(&b, "\n%s", c.URL)
		}
		if t := strings.TrimSpace(c.LogTail); t != "" {
			fence := "```"
			for strings.Contains(t, fence) {
				fence += "`"
			}
			fmt.Fprintf(&b, "\nLog tail:\n%s\n%s\n%s", fence, t, fence)
		}
		b.WriteString("\n")
	}
	if total > len(failed) {
		fmt.Fprintf(&b, "\n%d more failing checks are not shown.\n", total-len(failed))
	}
	b.WriteString("\nFind the cause from the log above, fix it, run the tests locally, then commit and push. ORBYTE will check CI again.")
	return b.String()
}

func kindOf(pr domain.PullRequest) string {
	if pr.Provider == "gitlab" {
		return "MR"
	}
	return "PR"
}

// FormatConflict is the message sent when the PR cannot merge cleanly.
func FormatConflict(pr domain.PullRequest) string {
	return fmt.Sprintf("Your %s #%d (%s) has merge conflicts with its base branch.\n\n"+
		"Fetch the latest base branch, rebase onto it (or merge it in), resolve the conflicts, run the tests, then push. "+
		"Use git push --force-with-lease if you rebased.", kindOf(pr), pr.Number, pr.URL)
}

// FormatReview is the message sent with new PR/MR comments (one at a time).
func FormatReview(pr domain.PullRequest, comments []domain.ReviewComment) string {
	const maxBody = 1500
	var b strings.Builder
	noun := "A new comment"
	if len(comments) > 1 {
		noun = "New comments"
	}
	fmt.Fprintf(&b, "%s on your %s #%d (%s):\n", noun, kindOf(pr), pr.Number, pr.URL)
	for i, c := range comments {
		where := ""
		if w := c.Where(); w != "" {
			where = " on " + w
		}
		body := c.Text()
		if len(body) > maxBody {
			body = body[:maxBody] + " [...]"
		}
		fmt.Fprintf(&b, "\n%d. [%s] %s%s:\n%s\n", i+1, c.ID, c.From(), where, body)
	}
	b.WriteString("\nIf it asks for a change: make it, run the tests, commit and push, then reply and resolve with:\n" +
		"  orbyte pr reply <id> \"Fixed in <commit>: <what changed>\" --resolve\n" +
		"If it is a question, answer with orbyte pr reply <id> \"...\" and leave it open. Use the id in [brackets]. Do not use gh or glab to comment.")
	return b.String()
}
