// Package observe polls code hosts for each session's PR/MR, records the facts,
// and routes CI failures back to the agent that owns the branch.
package observe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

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
	// NoResolve leaves answered review threads open (ORBYTE_RESOLVE_THREADS=0).
	NoResolve bool
	// Head reads an agent's worktree: its current commit and the origin
	// branches that point at it. Nil reads it with git.
	Head func(ctx context.Context, worktree string) (sha string, branches []string, err error)
	// OnBase reports whether the worktree's commit is already on origin's
	// base branch (nothing of the agent's own). Nil asks git.
	OnBase func(ctx context.Context, worktree, base string) bool
	// Now is the clock (tests); nil is time.Now.
	Now func() time.Time

	mu    sync.Mutex
	watch map[domain.SessionID]Watch
}

// Watch is what the observer knows about one session beyond its stored facts.
type Watch struct {
	// Problem says why Orbyte cannot watch the PR, e.g. no GitHub login.
	Problem string `json:"problem,omitempty"`
	// Held says what feedback is waiting because the agent is busy with you.
	Held string `json:"held,omitempty"`
	// looked is the commit last searched for a PR, and when.
	looked   string
	lookedAt time.Time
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
		return "No code host login: add a GitHub or GitLab token in Settings › GitHub and GitLab"
	case errors.As(err, &he) && (he.Status == 401):
		return "The " + he.Host + " token was rejected (401): it may have expired. Change it in Settings › GitHub and GitLab"
	case errors.As(err, &he) && (he.Status == 403 || he.Status == 429):
		return "The " + he.Host + " API refused or rate-limited Orbyte (" + strconv.Itoa(he.Status) + "); it will retry"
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
	if s.RemoteURL == "" || s.Branch == "" || s.Archived || s.Terminated && s.PR == nil {
		return nil // finished sessions without a PR need no polling
	}
	// A merged or closed PR needs no polling, unless the agent is still
	// running and may have new work in a new PR (a revert, a follow-up).
	settled := s.PR != nil && s.PR.State != domain.PROpen
	if settled && s.Terminated {
		return nil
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
	adopt := false
	switch {
	case s.PR == nil:
		pr, err = prov.FindPR(ctx, repo, s.RemoteBranch())
		if errors.Is(err, scm.ErrNoPR) {
			// Someone else may have pushed the agent's work to another
			// branch and opened the PR there (Core, or you by hand).
			pr, err = o.discover(ctx, s, prov, repo)
			adopt = true
		}
		if errors.Is(err, scm.ErrNoPR) {
			return nil
		}
	case settled:
		if pr, err = o.discover(ctx, s, prov, repo); errors.Is(err, scm.ErrNoPR) {
			return nil
		}
		adopt = true
	default:
		pr, err = prov.Observe(ctx, repo, s.PR.Number)
	}
	if err != nil {
		return err
	}
	isNew := s.PR == nil || adopt
	if adopt {
		o.Log.Info("found the agent's PR", "session", s.ID, "name", s.Name, "pr", pr.Number, "branch", pr.HeadBranch)
		s, err = o.Lifecycle.AdoptPR(ctx, s.ID, pr)
	} else {
		s, err = o.Lifecycle.ApplyPR(ctx, s.ID, pr)
	}
	if err != nil {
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

// lookEvery is how often the same commit is searched again for a PR.
const lookEvery = 2 * time.Minute

// discover finds a PR for the agent's work that its own branch name does not
// lead to: an origin branch pointing at the worktree's commit, or (on hosts
// that can say) any PR containing that commit. With the session's PR already
// merged or closed, only a different, newer PR counts. ErrNoPR when none.
func (o *Observer) discover(ctx context.Context, s domain.Session, prov scm.Provider, repo scm.Repo) (domain.PullRequest, error) {
	if s.Worktree == "" {
		return domain.PullRequest{}, scm.ErrNoPR
	}
	head := o.Head
	if head == nil {
		head = gitHead
	}
	sha, branches, err := head(ctx, s.Worktree)
	if err != nil || sha == "" || sha == s.BaseCommit || s.PR != nil && sha == s.PR.HeadSHA {
		return domain.PullRequest{}, scm.ErrNoPR // no work of its own yet, or nothing new since its PR
	}
	now := time.Now()
	if o.Now != nil {
		now = o.Now()
	}
	if w := o.Watch(s.ID); w.looked == sha && now.Sub(w.lookedAt) < lookEvery {
		return domain.PullRequest{}, scm.ErrNoPR
	}
	o.note(s.ID, func(w *Watch) { w.looked, w.lookedAt = sha, now })
	base := s.Target
	if s.PR != nil && s.PR.BaseBranch != "" {
		base = s.PR.BaseBranch
	}
	onBase := o.OnBase
	if onBase == nil {
		onBase = gitOnBase
	}
	if base != "" && onBase(ctx, s.Worktree, base) {
		return domain.PullRequest{}, scm.ErrNoPR // it only has what the base branch has (e.g. it pulled main)
	}

	ok := func(pr domain.PullRequest) bool {
		if s.PR != nil && pr.Number == s.PR.Number {
			return false
		}
		return pr.HeadSHA == sha || pr.State == domain.PROpen && s.PR == nil
	}
	skip := map[string]bool{"": true, "HEAD": true, s.Target: true}
	if s.PR != nil {
		skip[s.PR.BaseBranch] = true
	}
	if s.PR == nil {
		skip[s.RemoteBranch()] = true // already searched
	}
	for _, b := range branches {
		if skip[b] {
			continue
		}
		pr, err := prov.FindPR(ctx, repo, b)
		if err == nil && ok(pr) {
			return pr, nil
		}
		if err != nil && !errors.Is(err, scm.ErrNoPR) {
			return domain.PullRequest{}, err
		}
	}
	if cf, can := prov.(scm.CommitFinder); can {
		nums, err := cf.PRsForCommit(ctx, repo, sha)
		if err != nil {
			var he *scm.HTTPError
			if errors.As(err, &he) && he.Status == 404 {
				return domain.PullRequest{}, scm.ErrNoPR // commit not pushed
			}
			return domain.PullRequest{}, err
		}
		for i, n := range nums {
			if i == 3 {
				break
			}
			if s.PR != nil && n == s.PR.Number {
				continue
			}
			pr, err := prov.Observe(ctx, repo, n)
			if err != nil {
				return domain.PullRequest{}, err
			}
			if ok(pr) {
				return pr, nil
			}
		}
	}
	return domain.PullRequest{}, scm.ErrNoPR
}

// gitOnBase reports whether HEAD is already in origin/<base>.
func gitOnBase(ctx context.Context, dir, base string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "git", "-C", dir, "merge-base", "--is-ancestor", "HEAD", "refs/remotes/origin/"+base).Run() == nil
}

// gitHead reads the worktree's commit and the origin branches at it.
func gitHead(ctx context.Context, dir string) (string, []string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", nil, err
	}
	sha := strings.TrimSpace(string(out))
	out, err = exec.CommandContext(ctx, "git", "-C", dir, "for-each-ref", "--points-at", sha, "--format=%(refname)", "refs/remotes/origin").Output()
	if err != nil {
		return sha, nil, nil
	}
	var branches []string
	for _, l := range strings.Split(string(out), "\n") {
		if b, ok := strings.CutPrefix(strings.TrimSpace(l), "refs/remotes/origin/"); ok && b != "HEAD" {
			branches = append(branches, b)
		}
	}
	return sha, branches, nil
}

// free reports whether automation may type into the agent right now.
func free(s domain.Session) bool {
	return !s.Terminated && s.Activity != domain.ActivityExited && s.Activity != domain.ActivityPaused && !s.Resuming && !s.Activity.NeedsInput()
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

// reactReviews forwards PR comments the way agent-orchestrator does: each
// new comment as its own message as soon as it is seen, even mid-step (Claude
// Code queues it), but never while the agent is waiting on you or starting.
// Replies by the PR's author inside a thread are the agent answering (it
// posts with that account) and are left out; a resolved thread is done.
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
	// A thread Orbyte sent the agent, now answered in its thread by the
	// agent: resolve it, so the PR shows what is still open.
	if res, ok := prov.(scm.Resolver); ok && !o.NoResolve {
		resolved := map[string]bool{}
		for _, t := range domain.AnsweredThreads(comments, pr.Author, seen) {
			if err := res.ResolveThread(ctx, repo, pr, t); err != nil {
				o.Log.Warn("resolve review thread", "session", s.ID, "pr", pr.URL, "thread", t, "err", err)
				continue
			}
			resolved[t] = true
			o.Log.Info("resolved review thread", "session", s.ID, "name", s.Name, "pr", pr.URL, "thread", t)
		}
		if len(resolved) > 0 {
			var open []domain.ReviewComment
			for _, c := range comments {
				if !resolved[c.Thread] {
					open = append(open, c)
				}
			}
			comments = open
			o.Lifecycle.AddEvent(ctx, s.ID, "review", "", fmt.Sprintf("Resolved %d answered review thread(s) on %s #%d", len(resolved), kindOf(pr), pr.Number))
		}
	}
	comments = domain.WithoutAuthorReplies(comments, pr.Author)
	var fresh []domain.ReviewComment
	for _, c := range comments {
		if !seen[c.ID] {
			fresh = append(fresh, c)
		}
	}
	if len(fresh) == 0 {
		o.note(s.ID, func(w *Watch) { w.Held = "" })
		return nil
	}
	if !free(s) || s.Activity == domain.ActivityStarting {
		why := "has started"
		if s.Activity.NeedsInput() {
			why = "has its answer from you"
		}
		held := fmt.Sprintf("%d new comment(s) on %s #%d are waiting. Orbyte sends them once %s %s.", len(fresh), kindOf(pr), pr.Number, s.Name, why)
		if old := o.note(s.ID, func(w *Watch) { w.Held = held }); old.Held != held {
			o.Log.Info("review comments held", "session", s.ID, "name", s.Name, "count", len(fresh), "activity", s.Activity)
		}
		return nil
	}
	o.note(s.ID, func(w *Watch) { w.Held = "" })
	for _, c := range fresh {
		if err := o.Sender.Send(ctx, s.Runtime, FormatReview(pr, repo, c)); err != nil {
			return fmt.Errorf("send comment to %s: %w", s.Name, err)
		}
		if err := o.Lifecycle.TrackComments(ctx, s.ID, []domain.ReviewComment{c}, true); err != nil {
			return err
		}
	}
	o.Log.Info("sent PR comments", "session", s.ID, "name", s.Name, "count", len(fresh))
	return nil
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
	b.WriteString("\nFind the cause from the log above, fix it, run the tests locally, then commit and push. Orbyte will check CI again.")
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

// FormatReview is the message for one new PR/MR comment, with the exact
// gh or glab commands to answer it in its thread and resolve the thread.
func FormatReview(pr domain.PullRequest, repo scm.Repo, c domain.ReviewComment) string {
	const maxBody = 1500
	var b strings.Builder
	where := ""
	if w := c.Where(); w != "" {
		where = " on " + w
	}
	body := c.Text()
	if len(body) > maxBody {
		body = body[:maxBody] + " [...]"
	}
	fmt.Fprintf(&b, "New comment on your %s #%d (%s) from %s%s:\n%s\n\n", kindOf(pr), pr.Number, pr.URL, c.From(), where, body)
	b.WriteString("Address it: if it asks for a change, make it, run the tests, commit and push. Then answer in its thread")
	switch {
	case pr.Provider == "gitlab" && c.Thread != "":
		project := url.PathEscape(repo.Path)
		fmt.Fprintf(&b, ":\n  glab api --method POST \"projects/%s/merge_requests/%d/discussions/%s/notes\" -f body='<what you changed, or your answer>'\n", project, pr.Number, c.Thread)
		b.WriteString("Orbyte resolves the thread once you have answered in it.\n")
	case strings.HasPrefix(c.ID, "comment-"):
		fmt.Fprintf(&b, ":\n  gh api repos/%s/pulls/%d/comments/%s/replies -f body='<what you changed, or your answer>'\n", repo.Path, pr.Number, strings.TrimPrefix(c.ID, "comment-"))
		if c.Thread != "" {
			b.WriteString("Orbyte resolves the thread once you have answered in it.\n")
		}
	default:
		fmt.Fprintf(&b, " with a comment on the %s:\n  gh pr comment %d --body '<what you changed>'\n", kindOf(pr), pr.Number)
	}
	b.WriteString("Leave a question's thread open for the person who asked. Always reply inside the thread, never as a new top-level comment.")
	return b.String()
}
