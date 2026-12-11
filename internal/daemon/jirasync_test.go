package daemon

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

type syncTracker struct {
	mu          sync.Mutex
	issue       domain.Issue
	comments    []domain.IssueComment
	posted      []string
	transitions []string
}

func (f *syncTracker) Search(context.Context, string, int) ([]domain.Issue, error) { return nil, nil }
func (f *syncTracker) Get(context.Context, string) (domain.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issue, nil
}
func (f *syncTracker) Comment(_ context.Context, key, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posted = append(f.posted, key+": "+text)
	return nil
}
func (f *syncTracker) Transition(_ context.Context, key, to string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transitions = append(f.transitions, key+" -> "+to)
	return nil
}
func (f *syncTracker) Comments(context.Context, string) ([]domain.IssueComment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.IssueComment(nil), f.comments...), nil
}

// typed records what was typed into agents' terminals.
type typed struct {
	session.Runtime
	mu   sync.Mutex
	sent []string
}

func (r *typed) Screen(context.Context, string) (string, error) { return "", nil }

func (r *typed) Send(_ context.Context, name, text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, name+": "+text)
	return nil
}

func TestJiraSyncBothWays(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.OpenFile(filepath.Join(dir, "s.json"))
	if err != nil {
		t.Fatal(err)
	}
	tr := &syncTracker{issue: domain.Issue{Key: "PAY-7", Status: "In Progress", StatusGroup: "indeterminate", Description: "Add idempotency keys"},
		comments: []domain.IssueComment{{ID: "1", Author: "Priya", Text: "old comment"}}}
	rt := &typed{}
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Tracker: tr, JiraSyncPath: filepath.Join(dir, "jira-sync.json"),
		JiraSyncEvery: time.Nanosecond,
		Sessions:      session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}, Runtime: rt}}
	forge := domain.Session{ID: "m-1", Name: "Forge", Role: domain.RoleDev, Mission: "PAY-7", Runtime: "orbyte-m-1",
		Activity: domain.ActivityActive, CreatedAt: time.Now()}
	st.Create(ctx, forge)
	now := time.Now()
	st.CreatePlan(ctx, domain.Plan{Key: "PAY-6", Status: domain.PlanApproved, ApprovedAt: &now, Summary: "Old plan"})

	tick := func() {
		s.jsync.last = time.Time{}
		s.jiraSyncTick(ctx)
	}
	tick() // first look: only records
	if len(tr.posted) != 0 || len(rt.sent) != 0 {
		t.Fatalf("first look must be quiet: %v %v", tr.posted, rt.sent)
	}

	// A person comments; Orbyte's own comment is ignored; the description changes.
	tr.mu.Lock()
	tr.comments = append(tr.comments, domain.IssueComment{ID: "2", Author: "Priya", Text: "Keys must expire after 24h, not 48h"},
		domain.IssueComment{ID: "3", Author: "Yash", Text: "Orbyte: Pull request opened"})
	tr.issue.Description = "Add idempotency keys. They expire after 24 hours."
	tr.mu.Unlock()
	// While Forge waits on you, nothing is typed.
	st.Update(ctx, "m-1", func(x *domain.Session) error { x.Activity = domain.ActivityBlocked; return nil })
	tick()
	if len(rt.sent) != 0 {
		t.Fatalf("typed into a waiting agent: %v", rt.sent)
	}
	st.Update(ctx, "m-1", func(x *domain.Session) error { x.Activity = domain.ActivityIdle; return nil })
	tick()
	if len(rt.sent) != 1 || !strings.Contains(rt.sent[0], "from Priya") || !strings.Contains(rt.sent[0], "24h, not 48h") ||
		!strings.Contains(rt.sent[0], "expire after 24 hours") || strings.Contains(rt.sent[0], "Pull request opened") {
		t.Fatalf("sent %v", rt.sent)
	}
	if x, _ := st.Get(ctx, "m-1"); len(x.Events) == 0 || x.Events[len(x.Events)-1].From != "Jira" {
		t.Fatalf("history: %+v", x.Events)
	}
	tick()
	if len(rt.sent) != 1 {
		t.Fatalf("sent twice: %v", rt.sent)
	}

	// A new approved plan and a merge are commented once, with the done status.
	st.CreatePlan(ctx, domain.Plan{Key: "PAY-8", Status: domain.PlanApproved, ApprovedAt: &now, Summary: "Refund legs",
		Tasks: []domain.PlanTask{{ID: "t1", Role: domain.RoleDev, Title: "Split legs"}}})
	st.Update(ctx, "m-1", func(x *domain.Session) error {
		x.PR = &domain.PullRequest{Number: 9, URL: "https://github.com/a/b/pull/9", Title: "Keys", State: domain.PRMerged}
		return nil
	})
	tick()
	tick()
	// The plan's tasks stay in Orbyte: the card says only that it is planned.
	if len(tr.posted) != 2 || !strings.HasPrefix(tr.posted[0], "PAY-8: Orbyte · Planned") || strings.Contains(tr.posted[0], "Split legs") ||
		!strings.HasPrefix(tr.posted[1], "PAY-7: Orbyte · Merged") ||
		!strings.Contains(tr.posted[1], "#9 Keys (https://github.com/a/b/pull/9)") {
		t.Fatalf("posted %q", tr.posted)
	}
	if len(tr.transitions) != 0 {
		t.Fatalf("moved without a done status set: %v", tr.transitions)
	}
}

func TestSignOffComment(t *testing.T) {
	tr := &syncTracker{}
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Tracker: tr}
	x := domain.Session{Name: "Pixel", Mission: "PAY-9"}
	s.jiraOnSignOff(context.Background(), x, &domain.SignOff{Summary: "Done: keys", Commits: []string{"a", "b"},
		Files: []domain.FileChange{{Path: "refunds/keys.go", Added: 40, Deleted: 2}}, Added: 40, Deleted: 2})
	if len(tr.posted) != 1 || !strings.Contains(tr.posted[0], "Changes: 2 commits · 1 file · +40 −2") ||
		!strings.Contains(tr.posted[0], "Done: keys") || strings.Contains(tr.posted[0], "refunds/keys.go") {
		t.Fatalf("posted %q", tr.posted)
	}
	s.jiraOnSignOff(context.Background(), domain.Session{Mission: "P-1a2b3c"}, &domain.SignOff{})
	if len(tr.posted) != 1 {
		t.Fatal("commented on a plan id that is not a Jira key")
	}
}

func TestIsJiraKey(t *testing.T) {
	for k, want := range map[string]bool{"PAY-142": true, "AB2-1": true, "P-1a2b3c": false, "pay-1": false, "PAY-": false, "fix the bug": false} {
		if isJiraKey(k) != want {
			t.Errorf("isJiraKey(%q) = %v", k, !want)
		}
	}
}
