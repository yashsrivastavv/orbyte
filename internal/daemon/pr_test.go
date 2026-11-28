package daemon_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/client"
	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

type fakeGitLab struct {
	opened   []scm.OpenRequest
	comments []string
}

func (f *fakeGitLab) Name() string             { return "gitlab" }
func (f *fakeGitLab) Handles(host string) bool { return host == "gitlab.acme.io" }
func (f *fakeGitLab) FindPR(context.Context, scm.Repo, string) (domain.PullRequest, error) {
	return domain.PullRequest{}, scm.ErrNoPR
}
func (f *fakeGitLab) OpenPR(_ context.Context, r scm.Repo, req scm.OpenRequest) (domain.PullRequest, error) {
	f.opened = append(f.opened, req)
	return domain.PullRequest{Provider: "gitlab", Number: 7, URL: "https://gitlab.acme.io/" + r.Path + "/-/merge_requests/7",
		Title: req.Title, State: domain.PROpen, CI: domain.CIPending}, nil
}
func (f *fakeGitLab) Observe(context.Context, scm.Repo, int) (domain.PullRequest, error) {
	return domain.PullRequest{}, nil
}
func (f *fakeGitLab) LogTail(context.Context, scm.Repo, domain.Check, int) string { return "" }

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestOpenMergeRequestPushesBranch(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	// "origin" looks like a self-hosted GitLab remote, but pushes land in a local bare repo.
	bare := filepath.Join(t.TempDir(), "api.git")
	run(t, filepath.Dir(bare), "init", "-q", "--bare", "-b", "main", bare)
	repo := gitRepo(t)
	remote := "git@gitlab.acme.io:pay/api.git"
	run(t, repo, "remote", "add", "origin", remote)
	run(t, repo, "config", "url."+bare+".pushInsteadOf", remote)
	run(t, repo, "config", "url."+bare+".insteadOf", "fetch-only:"+remote)
	run(t, repo, "push", "-q", "origin", "main")

	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-pr-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	gl := &fakeGitLab{}
	ft := &fakeTracker{issues: map[string]domain.Issue{"PAY-142": {Key: "PAY-142", Summary: "Rounding"}}}
	srv := &daemon.Server{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{
			Store: st, Lifecycle: lifecycle.Manager{Store: st},
			Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
			Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte",
			MaxLive: 2, SCM: scm.Router{Providers: []scm.Provider{gl}},
		},
		Tracker: ft,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Issue: "PAY-142"})
	if err != nil {
		t.Fatal(err)
	}
	if forge.RemoteURL != remote {
		t.Fatalf("remote not captured: %q", forge.RemoteURL)
	}
	// Before the PR exists, a reviewer's comment goes to Forge's terminal.
	t.Setenv("ORBYTE_AGENT_NAME", "Lens")
	if res, err := c.CommentPR(ctx, "Forge", "round.go", 3, "guard zero legs", false); err != nil || !strings.Contains(res.Note, "no open PR") {
		t.Fatalf("early comment: %v %+v", err, res)
	}
	if _, err := c.OpenPR(ctx, "Forge", "", "", false); err == nil || !strings.Contains(err.Error(), "no commits") {
		t.Fatalf("want no-commits error, got %v", err)
	}
	os.WriteFile(filepath.Join(forge.Worktree, "round.go"), []byte("package pay\n"), 0o644)
	if _, err := c.OpenPR(ctx, "Forge", "", "", false); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("want uncommitted error, got %v", err)
	}
	run(t, forge.Worktree, "add", ".")
	run(t, forge.Worktree, "commit", "-q", "-m", "Round each refund leg half-even")

	s, err := c.OpenPR(ctx, "forge", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if s.PR == nil || s.PR.Number != 7 || s.Status != domain.StatusCIPending {
		t.Fatalf("session after pr open: %+v", s.Session)
	}
	req := gl.opened[0]
	if req.Title != "PAY-142: Round each refund leg half-even" || req.Base != "main" || req.Head != forge.Branch || !req.Draft ||
		!strings.Contains(req.Body, "Forge (Dev agent)") {
		t.Fatalf("open request %+v", req)
	}
	if got := run(t, bare, "log", "--format=%s", "-1", forge.Branch); got != "Round each refund leg half-even" {
		t.Fatalf("branch not pushed to origin: %q", got)
	}
	if len(ft.comments) != 1 || !strings.Contains(ft.comments[0], "Merge request opened by Forge (Dev agent): https://gitlab.acme.io/pay/api/-/merge_requests/7") {
		t.Fatalf("jira comments %v", ft.comments)
	}

	// With a PR, review comments go on the MR, signed by the reviewer.
	if _, err := c.CommentPR(ctx, "Forge", "round.go", 3, "guard zero legs", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CommentPR(ctx, "Forge", "", 0, "1 finding", true); err != nil {
		t.Fatal(err)
	}
	if len(gl.comments) != 2 || !strings.HasPrefix(gl.comments[0], "round.go:3 guard zero legs") || !strings.Contains(gl.comments[0], "via ORBYTE") ||
		!strings.Contains(gl.comments[1], domain.SummaryMarker) {
		t.Fatalf("mr comments %q", gl.comments)
	}
	t.Setenv("ORBYTE_AGENT_NAME", "")

	// A reply finds the comment ORBYTE delivered even if the host no longer
	// lists it, and by its bare number.
	_ = lifecycle.Manager{Store: st}.TrackComments(ctx, forge.ID, []domain.ReviewComment{{ID: "note-5", Thread: "d5", Author: "yash", Body: "why?"}}, true)
	if _, err := c.ReplyPR(ctx, "Forge", "5", "Because the refund legs must sum.", false); err != nil {
		t.Fatal(err)
	}
	if last := gl.comments[len(gl.comments)-1]; !strings.HasPrefix(last, "reply note-5 Because") {
		t.Fatalf("reply %q", last)
	}
	if _, err := c.ReplyPR(ctx, "Forge", "comment-99", "x", false); err == nil || !strings.Contains(err.Error(), "Open comments") {
		t.Fatalf("want a list of open comments, got %v", err)
	}

	// Agent cap: Forge + one more is the limit.
	if _, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "c"}); err == nil || !strings.Contains(err.Error(), "ORBYTE_MAX_AGENTS=2") {
		t.Fatalf("want cap error, got %v", err)
	}
}

func (f *fakeGitLab) ReviewComments(context.Context, scm.Repo, int) ([]domain.ReviewComment, error) {
	return nil, nil
}

func (f *fakeGitLab) Reply(_ context.Context, _ scm.Repo, _ int, to domain.ReviewComment, body string) error {
	f.comments = append(f.comments, "reply "+to.ID+" "+body)
	return nil
}

func (f *fakeGitLab) Resolve(context.Context, scm.Repo, int, domain.ReviewComment) error { return nil }
func (f *fakeGitLab) Comment(_ context.Context, _ scm.Repo, _ domain.PullRequest, path string, line int, body string) error {
	f.comments = append(f.comments, fmt.Sprintf("%s:%d %s", path, line, body))
	return nil
}
