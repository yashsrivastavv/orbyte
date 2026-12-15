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
	resolved []string
}

func (f *reviewHost) ReviewComments(context.Context, scm.Repo, int) ([]domain.ReviewComment, error) {
	return f.comments, nil
}

func (f *reviewHost) ResolveThread(_ context.Context, _ scm.Repo, _ domain.PullRequest, thread string) error {
	f.resolved = append(f.resolved, thread)
	var open []domain.ReviewComment
	for _, c := range f.comments {
		if c.Thread != thread {
			open = append(open, c)
		}
	}
	f.comments = open
	return nil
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
	if p := Problem(err); !strings.Contains(p, "Settings › GitHub and GitLab") {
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
		!strings.Contains(sender.sent[0], "Orbyte resolves the thread") {
		t.Fatalf("want only the root comment, with its thread: %v", sender.sent)
	}
	o.Tick(ctx)
	if len(sender.sent) != 1 {
		t.Fatal("sent twice")
	}
}

func TestAnsweredThreadsResolved(t *testing.T) {
	ctx := context.Background()
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	lc := lifecycle.Manager{Store: st}
	pr := domain.PullRequest{Provider: "gitlab", Author: "bot", Number: 4, State: domain.PROpen, HeadSHA: "a1", CI: domain.CIPassing}
	_ = st.Create(ctx, domain.Session{ID: "m-2", Name: "Forge", Branch: "orbyte/m-2", Runtime: "orbyte-m-2",
		RemoteURL: "git@gitlab.acme.io:acme/api.git", Activity: domain.ActivityActive, PR: &pr})
	host := &reviewHost{comments: []domain.ReviewComment{
		{ID: "n1", Author: "rev", Body: "rename this", Thread: "D1"},
		{ID: "n2", Author: "rev", Body: "add a test", Thread: "D2"},
		{ID: "n3", Author: "someone", Body: "drive-by", Thread: "D3"},
	}}
	host.pr = &pr
	sender := &fakeSender{}
	o := &Observer{Store: st, Lifecycle: lc, Router: scm.Router{Providers: []scm.Provider{host}}, Sender: sender,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	o.Tick(ctx)
	if len(sender.sent) != 3 || len(host.resolved) != 0 {
		t.Fatalf("sent %d, resolved %v", len(sender.sent), host.resolved)
	}
	// The agent answers D1 only; a reviewer answers D3 (not the agent's reply).
	host.comments = append(host.comments,
		domain.ReviewComment{ID: "n4", Author: "bot", Body: "Renamed.", Thread: "D1", InReply: true},
		domain.ReviewComment{ID: "n5", Author: "rev", Body: "+1", Thread: "D3", InReply: true})
	o.Tick(ctx)
	if len(host.resolved) != 1 || host.resolved[0] != "D1" {
		t.Fatalf("resolved %v, want [D1]", host.resolved)
	}
	if len(sender.sent) != 4 || !strings.Contains(sender.sent[3], "+1") {
		t.Fatalf("the reviewer's new reply should still reach the agent: %v", sender.sent)
	}
	// A thread answered by the agent and then reopened by the reviewer stays open.
	host.comments = append(host.comments,
		domain.ReviewComment{ID: "n6", Author: "bot", Body: "Added.", Thread: "D2", InReply: true},
		domain.ReviewComment{ID: "n7", Author: "rev", Body: "not quite", Thread: "D2", InReply: true})
	o.Tick(ctx)
	if len(host.resolved) != 1 {
		t.Fatalf("a thread with the reviewer's last word must stay open: %v", host.resolved)
	}
	o.NoResolve = true
	host.comments = append(host.comments, domain.ReviewComment{ID: "n8", Author: "bot", Body: "Fixed now.", Thread: "D2", InReply: true})
	o.Tick(ctx)
	if len(host.resolved) != 1 {
		t.Fatal("NoResolve must leave threads open")
	}
}
