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
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// QA's report to its Dev carries the commits with QA's tests and how to add
// them to the Dev's branch; once the Dev has them, they are not asked for
// again.
func TestQAReportCarriesItsTestCommits(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-qat-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
			Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
			Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	repo := gitRepo(t)

	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "normalise numbers"})
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(forge.Worktree, "num.go"), []byte("package num\n"), 0o644)
	run(t, forge.Worktree, "add", ".")
	run(t, forge.Worktree, "commit", "-q", "-m", "normalise numbers")
	sentry, err := c.Handoff(ctx, "Forge", "qa", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sentry.Prompt, "tests only") || !strings.Contains(sentry.Prompt, "adds them to the pull request") {
		t.Fatalf("QA prompt should say its tests go to the PR:\n%s", sentry.Prompt)
	}
	os.WriteFile(filepath.Join(sentry.Worktree, "num_test.go"), []byte("package num\n"), 0o644)
	run(t, sentry.Worktree, "add", ".")
	run(t, sentry.Worktree, "commit", "-q", "-m", "test dashes-only numbers")
	sha := strings.TrimSpace(gitOut(t, sentry.Worktree, "rev-parse", "HEAD"))

	t.Setenv("ORBYTE_AGENT_NAME", "Sentry")
	if _, err := c.Send(ctx, "Forge", "QA by Sentry: all tests pass."); err != nil {
		t.Fatal(err)
	}
	screen := waitScreen(t, rt, forge.Runtime, "git cherry-pick")
	if !strings.Contains(screen, "git cherry-pick "+sha) || !strings.Contains(screen, "test dashes-only numbers") {
		t.Fatalf("report should carry QA's commit %s:\n%s", sha, screen)
	}

	// Forge adds them; QA's next message asks for nothing more.
	asked := strings.Count(screen, "git cherry-pick")
	run(t, forge.Worktree, "cherry-pick", sha)
	if _, err := c.Send(ctx, "Forge", "QA by Sentry: still passing."); err != nil {
		t.Fatal(err)
	}
	screen = waitScreen(t, rt, forge.Runtime, "still passing")
	if strings.Count(screen, "git cherry-pick") != asked {
		t.Fatalf("tests already on Forge's branch were asked for again:\n%s", screen)
	}

	// A message from anyone else carries nothing extra.
	t.Setenv("ORBYTE_AGENT_NAME", "")
	os.WriteFile(filepath.Join(sentry.Worktree, "more_test.go"), []byte("package num\n"), 0o644)
	run(t, sentry.Worktree, "add", ".")
	run(t, sentry.Worktree, "commit", "-q", "-m", "more")
	if _, err := c.Send(ctx, "Forge", "hello from you"); err != nil {
		t.Fatal(err)
	}
	screen = waitScreen(t, rt, forge.Runtime, "hello from you")
	if strings.Count(screen, "git cherry-pick") != asked {
		t.Fatalf("your messages should not carry QA's tests:\n%s", screen)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
