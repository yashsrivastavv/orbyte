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

type reviewHost struct {
	fakeHost
	comments []domain.ReviewComment
}

func (f *reviewHost) ReviewComments(context.Context, scm.Repo, int) ([]domain.ReviewComment, error) {
	return f.comments, nil
}

func TestReviewCommentsAndConflicts(t *testing.T) {
	ctx := context.Background()
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	lc := lifecycle.Manager{Store: st}
	pr := domain.PullRequest{Provider: "github", Number: 482, URL: "https://github.com/acme/api/pull/482", State: domain.PROpen, HeadSHA: "a1", CI: domain.CIPassing}
	_ = st.Create(ctx, domain.Session{ID: "m-1", Name: "Forge", Branch: "orbyte/m-1", Runtime: "orbyte-m-1",
		RemoteURL: "git@gitlab.acme.io:acme/api.git", Activity: domain.ActivityIdle, PR: &pr})
	host := &reviewHost{}
	host.pr = &pr
	sender := &fakeSender{}
	o := &Observer{Store: st, Lifecycle: lc, Router: scm.Router{Providers: []scm.Provider{host}}, Sender: sender,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	host.comments = []domain.ReviewComment{{ID: "comment-1", Author: "priya", Body: "Use half-even rounding here.", Path: "refund.go", Line: 42}}
	o.Tick(ctx)
	o.Tick(ctx)
	if len(sender.sent) != 1 || !strings.Contains(sender.sent[0], "from priya on refund.go:42:\nUse half-even rounding here.") ||
		!strings.Contains(sender.sent[0], "gh api repos/acme/api/pulls/482/comments/1/replies") {
		t.Fatalf("review message sent %d times:\n%v", len(sender.sent), sender.sent)
	}

	// A second comment: only the new one goes out.
	host.comments = append(host.comments, domain.ReviewComment{ID: "review-9", Author: "lens-bot", Body: "Add a test for 5 legs."})
	o.Tick(ctx)
	if len(sender.sent) != 2 || strings.Contains(sender.sent[1], "half-even") || !strings.Contains(sender.sent[1], "Add a test for 5 legs.") {
		t.Fatalf("second message:\n%s", sender.sent[len(sender.sent)-1])
	}

	// Conflict: once per head commit; status shows it.
	host.pr.Conflict = true
	o.Tick(ctx)
	o.Tick(ctx)
	if len(sender.sent) != 3 || !strings.Contains(sender.sent[2], "has merge conflicts") {
		t.Fatalf("conflict messages: %d", len(sender.sent))
	}
	if s, _ := st.Get(ctx, "m-1"); s.Status() != domain.StatusConflict {
		t.Fatalf("status %s", s.Status())
	}
	host.pr.HeadSHA = "a2" // pushed, still conflicting
	o.Tick(ctx)
	if len(sender.sent) != 4 {
		t.Fatal("a new head that still conflicts should be reported again")
	}
}

func TestReviewHeldWhileAgentNeedsYou(t *testing.T) {
	ctx := context.Background()
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	lc := lifecycle.Manager{Store: st}
	pr := domain.PullRequest{Provider: "github", Number: 7, State: domain.PROpen, HeadSHA: "a1", CI: domain.CIPassing}
	_ = st.Create(ctx, domain.Session{ID: "m-1", Name: "Anvil", Branch: "orbyte/m-1", Runtime: "orbyte-m-1",
		RemoteURL: "git@gitlab.acme.io:acme/api.git", Activity: domain.ActivityBlocked, Attention: "Wants to use Bash: make", PR: &pr})
	host := &reviewHost{comments: []domain.ReviewComment{{ID: "issuecomment-1", Author: "yash", Body: "Handle 0 legs"}}}
	host.pr = &pr
	sender := &fakeSender{}
	o := &Observer{Store: st, Lifecycle: lc, Router: scm.Router{Providers: []scm.Provider{host}}, Sender: sender,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	o.Tick(ctx)
	if len(sender.sent) != 0 || !strings.Contains(o.Watch("m-1").Held, "1 new comment(s) on PR #7") {
		t.Fatalf("should hold, not send: %v %+v", sender.sent, o.Watch("m-1"))
	}
	_, _ = lc.ApplyHook(ctx, "m-1", domain.ActivityIdle, "")
	o.Tick(ctx)
	if len(sender.sent) != 1 || o.Watch("m-1").Held != "" {
		t.Fatalf("should send once free: %d %+v", len(sender.sent), o.Watch("m-1"))
	}
}

func TestProblemSentences(t *testing.T) {
	if p := Problem(&scm.HTTPError{Host: "github", Status: 401}); !strings.Contains(p, "rejected") {
		t.Error(p)
	}
	_, err := scm.Router{}.For(scm.Repo{Host: "github.com"})
	if p := Problem(err); !strings.Contains(p, "gh auth login") {
		t.Error(p)
	}
}

func TestAuthorRepliesDroppedAndDelivery(t *testing.T) {
	ctx := context.Background()
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	lc := lifecycle.Manager{Store: st}
	pr := domain.PullRequest{Provider: "github", Author: "yash", Number: 3, State: domain.PROpen, HeadSHA: "a1", CI: domain.CIPassing}
	_ = st.Create(ctx, domain.Session{ID: "m-1", Name: "Anvil", Branch: "orbyte/m-1", Runtime: "orbyte-m-1",
		RemoteURL: "git@gitlab.acme.io:acme/api.git", Activity: domain.ActivityWaiting, Attention: "Pick one", PR: &pr})
	host := &reviewHost{comments: []domain.ReviewComment{
		{ID: "comment-1", Author: "yash", Body: "what is this file?", Path: "a.py", Line: 1, Thread: "T1"},
		{ID: "comment-2", Author: "yash", Body: "It renders the portrait.", Path: "a.py", Line: 1, Thread: "T1", InReply: true},
	}}
	host.pr = &pr
	sender := &fakeSender{}
	o := &Observer{Store: st, Lifecycle: lc, Router: scm.Router{Providers: []scm.Provider{host}}, Sender: sender,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	o.Tick(ctx)
	if len(sender.sent) != 0 || !strings.Contains(o.Watch("m-1").Held, "1 new comment(s)") {
		t.Fatalf("held while waiting on the user: %d %+v", len(sender.sent), o.Watch("m-1"))
	}
	// Mid-step is fine: Claude Code queues it for the next turn.
	_, _ = lc.ApplyHook(ctx, "m-1", domain.ActivityActive, "")
	o.Tick(ctx)
	if len(sender.sent) != 1 || !strings.Contains(sender.sent[0], "what is this file?") || strings.Contains(sender.sent[0], "renders") ||
		!strings.Contains(sender.sent[0], `threadId: "T1"`) {
		t.Fatalf("want only the root comment, with its thread: %v", sender.sent)
	}
	o.Tick(ctx)
	if len(sender.sent) != 1 {
		t.Fatal("sent twice")
	}
}
