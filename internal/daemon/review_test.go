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
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

func TestReviewAgentStartsOnDevBranch(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-rv-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
			Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
			Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	repo := gitRepo(t)

	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "fix rounding", Mission: "PAY-142"})
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(forge.Worktree, "round.go"), []byte("package pay\n"), 0o644)
	run(t, forge.Worktree, "add", ".")
	run(t, forge.Worktree, "commit", "-q", "-m", "round legs")

	lens, err := c.Review(ctx, "Forge", "", "focus on 5-leg refunds")
	if err != nil {
		t.Fatal(err)
	}
	if lens.Name != "Lens" || lens.Role != domain.RoleReview || lens.ReviewOf != forge.ID || lens.Mission != "PAY-142" {
		t.Fatalf("reviewer %+v", lens.Session)
	}
	if _, err := os.Stat(filepath.Join(lens.Worktree, "round.go")); err != nil {
		t.Fatal("reviewer worktree should contain the Dev agent's commit")
	}
	for _, want := range []string{"Review the work of Forge (Dev agent)", "orbyte pr comment Forge --file", "--summary", "focus on 5-leg refunds", "Ticket: PAY-142"} {
		if !strings.Contains(lens.Prompt, want) {
			t.Fatalf("reviewer prompt missing %q:\n%s", want, lens.Prompt)
		}
	}
	sentry, err := c.Handoff(ctx, "Forge", "qa", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if sentry.Reused || sentry.Name != "Sentry" || sentry.Role != domain.RoleQA || sentry.ReviewOf != forge.ID ||
		!strings.Contains(sentry.Prompt, "Test the work of Forge") || !strings.Contains(sentry.Prompt, "all tests pass") {
		t.Fatalf("qa agent %+v", sentry.Session)
	}
	// A second drop on QA asks Sentry to look again; it does not start a copy.
	again, err := c.Handoff(ctx, "Forge", "qa", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Reused || again.ID != sentry.ID {
		t.Fatalf("second hand-off should reuse Sentry: %+v", again)
	}
	if ev := again.Events[len(again.Events)-1]; ev.From != "Forge" || !strings.Contains(ev.Text, "Look at Forge's work again") {
		t.Fatalf("look-again message %+v", ev)
	}
	if n, _ := c.List(ctx); countRole(n, domain.RoleQA) != 1 {
		t.Fatalf("want one QA agent, have %d", countRole(n, domain.RoleQA))
	}
	// --new starts another one on purpose.
	second, err := c.Handoff(ctx, "Forge", "qa", "", "", true)
	if err != nil || second.Reused || second.ID == sentry.ID {
		t.Fatalf("--new should start another QA agent: %+v %v", second, err)
	}
	if _, err := c.Handoff(ctx, "Forge", "dev", "", "", false); err == nil {
		t.Fatal("hand-off to dev should be refused")
	}
	if _, err := c.Review(ctx, "nobody", "", ""); err == nil {
		t.Fatal("unknown dev should fail")
	}
}

func countRole(all []daemon.SessionDTO, r domain.Role) int {
	n := 0
	for _, s := range all {
		if s.Role == r {
			n++
		}
	}
	return n
}
