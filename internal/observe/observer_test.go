package observe

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

type fakeHost struct {
	pr       *domain.PullRequest
	observes int
}

func (f *fakeHost) Name() string             { return "gitlab" }
func (f *fakeHost) Handles(host string) bool { return host == "gitlab.acme.io" }
func (f *fakeHost) FindPR(_ context.Context, _ scm.Repo, branch string) (domain.PullRequest, error) {
	if f.pr == nil {
		return domain.PullRequest{}, scm.ErrNoPR
	}
	return *f.pr, nil
}
func (f *fakeHost) OpenPR(context.Context, scm.Repo, scm.OpenRequest) (domain.PullRequest, error) {
	return *f.pr, nil
}
func (f *fakeHost) Observe(context.Context, scm.Repo, int) (domain.PullRequest, error) {
	f.observes++
	return *f.pr, nil
}
func (f *fakeHost) LogTail(_ context.Context, _ scm.Repo, c domain.Check, _ int) string {
	return "--- FAIL: TestRefund\n    got 33.33 want 33.34"
}

type fakeSender struct{ sent []string }

func (f *fakeSender) Send(_ context.Context, name, text string) error {
	f.sent = append(f.sent, name+"\n"+text)
	return nil
}

func TestCIFailureReachesTheSameAgentOnce(t *testing.T) {
	ctx := context.Background()
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	lc := lifecycle.Manager{Store: st}
	_ = st.Create(ctx, domain.Session{ID: "m-1", Name: "Forge", Role: domain.RoleDev, Branch: "orbyte/m-1",
		Runtime: "orbyte-m-1", RemoteURL: "git@gitlab.acme.io:pay/api.git", Activity: domain.ActivityIdle, Mission: "PAY-142"})
	_ = st.Create(ctx, domain.Session{ID: "m-2", Name: "Lone", Branch: "orbyte/m-2", RemoteURL: "/local/path"})

	host := &fakeHost{}
	sender := &fakeSender{}
	var announced []string
	o := &Observer{Store: st, Lifecycle: lc, Router: scm.Router{Providers: []scm.Provider{host}}, Sender: sender,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnNewPR: func(_ context.Context, s domain.Session, pr domain.PullRequest) {
			announced = append(announced, s.Mission+" "+pr.URL)
		}}

	o.Tick(ctx) // no MR yet
	if s, _ := st.Get(ctx, "m-1"); s.PR != nil || len(sender.sent) != 0 {
		t.Fatal("nothing should happen before an MR exists")
	}

	host.pr = &domain.PullRequest{Provider: "gitlab", Number: 7, URL: "https://gitlab.acme.io/pay/api/-/merge_requests/7",
		State: domain.PROpen, HeadSHA: "abc", CI: domain.CIFailing,
		Checks: []domain.Check{{ID: "501", Name: "test:unit", Failed: true, URL: "https://j/501"}, {ID: "502", Name: "build", Status: "success"}}}
	o.Tick(ctx)
	s, _ := st.Get(ctx, "m-1")
	if s.PR == nil || s.Status() != domain.StatusCIFailed {
		t.Fatalf("PR facts not recorded: %+v", s.PR)
	}
	if len(announced) != 1 || !strings.HasPrefix(announced[0], "PAY-142 https://") {
		t.Fatalf("new MR should be announced once: %v", announced)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("want 1 message, got %d", len(sender.sent))
	}
	msg := sender.sent[0]
	if !strings.HasPrefix(msg, "orbyte-m-1\nCI is failing on your MR #7") || !strings.Contains(msg, "Failed: test:unit") ||
		!strings.Contains(msg, "got 33.33 want 33.34") || strings.Contains(msg, "Failed: build") {
		t.Fatalf("message:\n%s", msg)
	}

	o.Tick(ctx) // same failure, same commit: no repeat
	if len(sender.sent) != 1 || len(announced) != 1 {
		t.Fatalf("duplicate nudge or announcement: %d %d", len(sender.sent), len(announced))
	}

	// A new commit that fails again is a new signature, but the agent is now
	// waiting on the user, so nothing is typed into its terminal.
	host.pr.HeadSHA = "def"
	_, _ = lc.ApplyActivity(ctx, "m-1", domain.ActivityBlocked)
	o.Tick(ctx)
	if len(sender.sent) != 1 {
		t.Fatal("must never type into a session waiting on the user")
	}
	_, _ = lc.ApplyActivity(ctx, "m-1", domain.ActivityIdle)
	o.Tick(ctx)
	if len(sender.sent) != 2 {
		t.Fatal("new failure should be sent once the agent is free")
	}

	// Merged: status shows merged and polling stops.
	host.pr.State, host.pr.CI = domain.PRMerged, domain.CIPassing
	o.Tick(ctx)
	before := host.observes
	o.Tick(ctx)
	if s, _ := st.Get(ctx, "m-1"); s.Status() != domain.StatusMerged || host.observes != before {
		t.Fatalf("merged PR: status %s, observes %d -> %d", s.Status(), before, host.observes)
	}
}

func (f *fakeHost) ReviewComments(context.Context, scm.Repo, int) ([]domain.ReviewComment, error) {
	return nil, nil
}

func (f *fakeHost) Reply(context.Context, scm.Repo, int, domain.ReviewComment, string) error {
	return nil
}

func (f *fakeHost) Resolve(context.Context, scm.Repo, int, domain.ReviewComment) error { return nil }
func (f *fakeHost) Comment(context.Context, scm.Repo, domain.PullRequest, string, int, string) error {
	return nil
}
