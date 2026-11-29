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

func TestResidentCoreWatchesTheCrew(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-core-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	lc := lifecycle.Manager{Store: st}
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: session.Manager{Store: st, Lifecycle: lc,
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt, MaxLive: 1,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	if _, err := c.Core(ctx); err == nil {
		t.Fatal("no Core yet")
	}
	core, err := c.StartCore(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if !core.Resident || core.Name != "Core" || core.Role != domain.RoleCore || !strings.Contains(core.Prompt, "orbyte peek <name>") {
		t.Fatalf("core %+v", core.Session)
	}
	if _, err := os.Stat(filepath.Join(data, "wt", "_core", claudecode.SettingsFile)); err != nil {
		t.Fatal("Core needs hooks in its folder")
	}
	if again, _ := c.StartCore(ctx, false); again.ID != core.ID {
		t.Fatal("starting Core twice returns the same Core")
	}
	lc.ApplyActivity(ctx, core.ID, domain.ActivityIdle) // Core is ready

	// Core does not count toward the cap of 1 worker.
	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "fix it", Mission: "PAY-9"})
	if err != nil {
		t.Fatalf("worker should start despite Core running with cap 1: %v", err)
	}
	srv.Reap(ctx) // first look
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityActive)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityBlocked)
	srv.Reap(ctx)
	screen := waitScreen(t, rt, core.Runtime, "waiting for input")
	if !strings.Contains(screen, "ORBYTE update:") || !strings.Contains(screen, "Forge (Dev, PAY-9) is waiting for input") {
		t.Fatalf("Core did not get the update:\n%s", screen)
	}

	// While Core itself waits on the user, updates are held, then delivered.
	lc.ApplyActivity(ctx, core.ID, domain.ActivityWaiting)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityActive)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityIdle)
	srv.Reap(ctx)
	if s, _ := rt.Capture(ctx, core.Runtime); strings.Contains(s, "finished its turn") {
		t.Fatal("update typed into Core while it was waiting on the user")
	}
	lc.ApplyActivity(ctx, core.ID, domain.ActivityIdle)
	srv.Reap(ctx)
	waitScreen(t, rt, core.Runtime, "Forge (Dev, PAY-9) finished its turn")
}

func waitScreen(t *testing.T, rt tmux.Runtime, name, want string) string {
	t.Helper()
	var s string
	for i := 0; i < 60; i++ {
		s, _ = rt.Capture(context.Background(), name)
		if strings.Contains(s, want) {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("screen never showed %q:\n%s", want, s)
	return s
}

// A new Core picks up the last Core's conversation, unless asked for a fresh one.
func TestCoreResumesItsConversation(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-core-r-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	tr := filepath.Join(data, "5f1c2a90-aaaa-bbbb-cccc-0123456789ab.jsonl")
	os.WriteFile(tr, []byte("{}\n"), 0o600)
	old := domain.Session{ID: "c-old", Name: "Core", Role: domain.RoleCore, Resident: true, Terminated: true,
		Transcript: tr, CreatedAt: time.Now().Add(-time.Hour)}
	if err := st.Create(ctx, old); err != nil {
		t.Fatal(err)
	}
	core, err := c.StartCore(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if core.Transcript != tr || !strings.Contains(core.Events[0].Text, "earlier conversation") {
		t.Fatalf("Core did not resume: %+v", core.Session)
	}
	if _, err := c.Kill(ctx, string(core.ID), false); err != nil {
		t.Fatal(err)
	}
	fresh, err := c.StartCore(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Transcript != "" || strings.Contains(fresh.Events[0].Text, "earlier") {
		t.Fatalf("--fresh resumed anyway: %+v", fresh.Session)
	}
}
