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

// When a Dev's MR merges, Orbyte stops the Dev and its QA agent once they are
// quiet, removes clean worktrees and keeps the branches; a fresh merge, or a
// Dev given more to do after it, is left running.
func TestWrapUpWhenThePRMerges(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-wrap-%d", time.Now().UnixNano())}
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
	sentry, err := c.Handoff(ctx, forge.Name, "qa", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	mergedAt := time.Now()
	merge := func(id domain.SessionID) {
		st.Update(ctx, id, func(x *domain.Session) error {
			x.PR = &domain.PullRequest{Provider: "gitlab", Number: 1739, State: domain.PRMerged}
			x.Activity = domain.ActivityIdle
			x.Events = append(x.Events, domain.Event{At: mergedAt, Kind: "merged", Text: "MR #1739 merged"})
			return nil
		})
	}
	merge(forge.ID)

	if got := srv.WrapUpMerged(ctx, mergedAt.Add(30*time.Second)); len(got) != 0 {
		t.Fatalf("wrapped up right after the merge: %v", got)
	}
	// Given more to do after the merge (a revert): left running.
	st.Update(ctx, forge.ID, func(x *domain.Session) error {
		x.Events = append(x.Events, domain.Event{At: mergedAt.Add(time.Minute), Kind: "message", From: "Core", Text: "revert it"})
		return nil
	})
	if got := srv.WrapUpMerged(ctx, mergedAt.Add(5*time.Minute)); len(got) != 0 {
		t.Fatalf("wrapped up an agent given new work: %v", got)
	}
	st.Update(ctx, forge.ID, func(x *domain.Session) error {
		x.Events = x.Events[:len(x.Events)-1]
		return nil
	})
	got := srv.WrapUpMerged(ctx, mergedAt.Add(3*time.Minute))
	if len(got) != 1 || got[0] != forge.ID {
		t.Fatalf("wrapped up %v", got)
	}
	f, _ := st.Get(ctx, forge.ID)
	q, _ := st.Get(ctx, sentry.ID)
	if !f.Terminated || !q.Terminated {
		t.Fatalf("not stopped: forge %v sentry %v", f.Terminated, q.Terminated)
	}
	if alive, _ := rt.Alive(ctx, f.Runtime); alive {
		t.Fatal("Forge's tmux session still running")
	}
	if _, err := os.Stat(f.Worktree); !os.IsNotExist(err) {
		t.Fatalf("clean worktree not removed: %v", err)
	}
	if out, err := exec.Command("git", "-C", repo, "branch", "--list", f.Branch).Output(); err != nil || !strings.Contains(string(out), f.Branch) {
		t.Fatalf("branch should stay: %q %v", out, err)
	}
	last := f.Events[len(f.Events)-1]
	if last.Kind != "wrapped" || !strings.Contains(last.Text, "MR !1739 merged: wrapped up") || !strings.Contains(last.Text, sentry.Name) {
		t.Fatalf("event %+v", last)
	}
	if got := srv.WrapUpMerged(ctx, mergedAt.Add(10*time.Minute)); len(got) != 0 {
		t.Fatalf("wrapped up twice: %v", got)
	}
}
