// Package observe polls code hosts for each session's PR/MR, records the facts,
// and routes CI failures back to the agent that owns the branch.
package observe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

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
}

// Tick observes every session that has a branch on a known code host.
func (o *Observer) Tick(ctx context.Context) {
	all, err := o.Store.List(ctx)
	if err != nil {
		o.Log.Warn("observe: list sessions", "err", err)
		return
	}
	for _, s := range all {
		if err := o.observe(ctx, s); err != nil {
			o.Log.Debug("observe", "session", s.ID, "err", err)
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
	return o.react(ctx, s, prov, repo, pr)
}

// react sends a failing-CI message to the agent, once per failure signature,
// and never to a session that is finished or waiting on the user.
func (o *Observer) react(ctx context.Context, s domain.Session, prov scm.Provider, repo scm.Repo, pr domain.PullRequest) error {
	sig := pr.CIFailureSignature()
	if sig == "" || sig == s.LastNudge || pr.State != domain.PROpen {
		return nil
	}
	if s.Terminated || s.Activity == domain.ActivityExited || s.Activity.NeedsInput() {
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
