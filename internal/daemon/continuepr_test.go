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

// prHost is a code host with one merge request, !7, from branch feature/old.
type prHost struct {
	scm.Provider
	state domain.PRState
	fork  bool
	url   string
}

func (h *prHost) Handles(host string) bool { return host == "localhost" }
func (h *prHost) Observe(context.Context, scm.Repo, int) (domain.PullRequest, error) {
	return domain.PullRequest{Provider: "gitlab", Number: 7, URL: h.url, State: h.state, HeadBranch: "feature/old", Fork: h.fork}, nil
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Asking for changes with a link to an existing merge request continues that
// merge request: the agent starts on its branch, with its commits, and its
// pushes go to that branch, instead of a new branch and a second MR.
func TestDevContinuesTheLinkedMergeRequest(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	// origin has main and feature/old (last week's MR) with its own commit.
	origin := filepath.Join(data, "team", "app.git")
	os.MkdirAll(origin, 0o755)
	git(t, origin, "init", "-q", "--bare", "-b", "main")
	seed := filepath.Join(data, "seed")
	git(t, data, "clone", "-q", origin, seed)
	git(t, seed, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, seed, "push", "-q", "origin", "main")
	git(t, seed, "checkout", "-q", "-b", "feature/old")
	os.WriteFile(filepath.Join(seed, "old.txt"), []byte("last week"), 0o644)
	git(t, seed, "add", ".")
	git(t, seed, "commit", "-qm", "last week's change")
	git(t, seed, "push", "-q", "origin", "feature/old")
	// Your checkout, with origin given as a code-host-looking URL.
	repo := filepath.Join(data, "checkout")
	git(t, data, "clone", "-q", "file://localhost"+origin, repo)
	url := "https://localhost" + strings.TrimSuffix(origin, ".git") + "/-/merge_requests/7"

	host := &prHost{state: domain.PROpen, url: url}
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-cpr-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: session.Manager{Store: st,
		Lifecycle: lifecycle.Manager{Store: st}, Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte",
		SCM: scm.Router{Providers: []scm.Provider{host}}}}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	s, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "Rename the field, the MR is already raised: " + url, Role: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Worktree, "old.txt")); err != nil {
		t.Fatal("the agent did not start on the merge request's branch")
	}
	x, _ := srv.Sessions.Store.Get(ctx, s.ID)
	if x.PushTo != "feature/old" || x.PR == nil || x.PR.Number != 7 {
		t.Fatalf("pushTo=%q pr=%+v", x.PushTo, x.PR)
	}
	if !strings.Contains(x.Prompt, "git push origin HEAD:feature/old") || !strings.Contains(x.Prompt, "Do not create another branch") {
		t.Fatalf("prompt: %s", x.Prompt)
	}
	// Its work lands on feature/old.
	os.WriteFile(filepath.Join(s.Worktree, "new.txt"), []byte("today"), 0o644)
	git(t, s.Worktree, "add", "new.txt")
	git(t, s.Worktree, "commit", "-qm", "today's change")
	if err := workspace.Push(ctx, s.Worktree, x.RemoteBranch()); err != nil {
		t.Fatal(err)
	}
	if log := git(t, origin, "log", "--format=%s", "feature/old"); !strings.HasPrefix(log, "today's change\nlast week's change") {
		t.Fatalf("feature/old: %q", log)
	}
	// A second Dev agent on the same MR is refused.
	if _, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "also " + url, Role: "dev"}); err == nil || !strings.Contains(err.Error(), "already working on") {
		t.Fatalf("second agent on the MR: %v", err)
	}
	c.Kill(ctx, s.Name, false)

	// A merged MR is not continued: new branch from main, and the agent is told.
	host.state = domain.PRMerged
	m, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "Follow up on " + url, Role: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	y, _ := srv.Sessions.Store.Get(ctx, m.ID)
	if y.PushTo != "" || !strings.Contains(y.Prompt, "already merged") {
		t.Fatalf("merged: pushTo=%q prompt=%q", y.PushTo, y.Prompt)
	}
	if _, err := os.Stat(filepath.Join(m.Worktree, "old.txt")); err == nil {
		t.Fatal("started on a merged MR's branch")
	}
}
