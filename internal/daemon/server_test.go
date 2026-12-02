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

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func TestCrewFlowEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, err := store.OpenFile(filepath.Join(data, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-e2e-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })

	srv := &daemon.Server{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{
			Store: st, Lifecycle: lifecycle.Manager{Store: st},
			Worktrees: workspace.Manager{Root: filepath.Join(data, "worktrees")},
			Runtime:   rt,
			// A stand-in for Claude Code: prints its task and echoes what it is sent.
			Agent:     claudecode.Adapter{Command: []string{"sh", "-c", `echo "task: $0"; cat`}},
			OrbyteBin: "/usr/local/bin/orbyte", Addr: "127.0.0.1:0",
		},
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	repo := gitRepo(t)

	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "fix rounding", Mission: "PAY-142"})
	if err != nil {
		t.Fatal(err)
	}
	if forge.Name != "Forge" || forge.RoleLabel != "Dev" || forge.Status != domain.StatusStarting {
		t.Fatalf("unexpected spawn %+v", forge)
	}
	if _, err := os.Stat(filepath.Join(forge.Worktree, claudecode.SettingsFile)); err != nil {
		t.Fatal("hooks were not installed in the worktree")
	}
	sentry, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "test rounding", Role: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	if sentry.Name != "Sentry" || !strings.Contains(sentry.Hands, "Sentry's hands (QA)") {
		t.Fatalf("unexpected QA spawn %+v", sentry)
	}
	if _, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "x", Name: "sentry"}); err == nil {
		t.Fatal("duplicate live name should be rejected")
	}

	// Hooks drive activity; display status is derived.
	if err := c.Hook(ctx, string(forge.ID), "claude-code", "pre-tool-use"); err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Get(ctx, "forge"); s.Status != domain.StatusWorking {
		t.Fatalf("after pre-tool-use want working, got %s", s.Status)
	}
	_ = c.Hook(ctx, string(sentry.ID), "claude-code", "permission-request")
	if s, _ := c.Get(ctx, "Sentry"); s.Status != domain.StatusNeedsInput {
		t.Fatalf("after permission-request want needs_input, got %s", s.Status)
	}

	// Rename by name, then message by the new name.
	if s, err := c.Rename(ctx, "Sentry", "Hawk"); err != nil || s.Name != "Hawk" {
		t.Fatalf("rename: %v %+v", err, s)
	}
	if _, err := c.Send(ctx, "hawk", "also test a 5-leg refund"); err != nil {
		t.Fatal(err)
	}
	var screen string
	for i := 0; i < 40; i++ {
		screen, _ = rt.Capture(ctx, sentry.Runtime)
		if strings.Contains(screen, "5-leg refund") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(screen, "task: test rounding") || !strings.Contains(screen, "5-leg refund") {
		t.Fatalf("agent terminal missing task or message:\n%s", screen)
	}

	// The history shows who started it and who messaged it.
	if s, _ := c.Get(ctx, "hawk"); len(s.Events) < 3 || s.Events[0].Kind != "spawn" ||
		s.Events[len(s.Events)-1].From != "You" || !strings.Contains(s.Events[len(s.Events)-1].Text, "5-leg refund") {
		t.Fatalf("events %+v", s.Events)
	}
	if s, _ := c.Get(ctx, "hawk"); s.Attention != "Wants permission" {
		t.Fatalf("attention %q", s.Attention)
	}
	// Claude idling at its prompt is not a request for the user.
	_ = c.HookFull(ctx, string(forge.ID), "claude-code", "notification", "",
		claudecode.HookDetail{NotificationType: "idle_prompt", Message: "Claude is waiting for your input"})
	if s, _ := c.Get(ctx, "forge"); s.Status == domain.StatusNeedsInput || s.Attention != "" {
		t.Fatalf("idle_prompt should not need you: %s %q", s.Status, s.Attention)
	}
	_ = c.HookFull(ctx, string(forge.ID), "claude-code", "notification", "",
		claudecode.HookDetail{NotificationType: "permission_prompt", Message: "Claude needs your permission to use Bash"})
	if s, _ := c.Get(ctx, "forge"); s.Status != domain.StatusNeedsInput || s.Attention != "Claude needs your permission to use Bash" {
		t.Fatalf("permission_prompt: %s %q", s.Status, s.Attention)
	}
	if _, err := c.Keys(ctx, "forge", "rm -rf"); err == nil {
		t.Fatal("arbitrary keys must be refused")
	}
	// No menu is on its screen: a digit would only be typed into its box.
	if _, err := c.Keys(ctx, "forge", "1"); err == nil || !strings.Contains(err.Error(), "not asking anything") {
		t.Fatalf("digit with no menu: %v", err)
	}

	// Switching model restarts the agent with its conversation kept.
	_ = c.Hook(ctx, string(forge.ID), "claude-code", "pre-tool-use")
	if _, err := c.SetModel(ctx, "forge", "sonnet", false); err == nil {
		t.Fatal("switching mid-step needs force")
	}
	if _, err := c.SetModel(ctx, "forge", "--bad", true); err == nil {
		t.Fatal("bad model accepted")
	}
	m, err := c.SetModel(ctx, "forge", "sonnet", true)
	if err != nil || m.Model != "sonnet" || m.Status != domain.StatusStarting {
		t.Fatalf("set model: %v %+v", err, m)
	}
	for i := 0; i < 40; i++ {
		if alive, _ := rt.Alive(ctx, forge.Runtime); alive {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if alive, _ := rt.Alive(ctx, forge.Runtime); !alive {
		t.Fatal("agent was not restarted")
	}

	// A dirty worktree survives kill --rm-worktree.
	if err := os.WriteFile(filepath.Join(forge.Worktree, "fix.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := c.Kill(ctx, "Forge", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.WorktreeRemoved || !strings.Contains(res.Note, "uncommitted") || res.Session.Status != domain.StatusDone {
		t.Fatalf("kill result %+v", res)
	}
	if _, err := os.Stat(forge.Worktree); err != nil {
		t.Fatal("dirty worktree was deleted")
	}
	// The name Forge is free again once its holder is done.
	if again, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "next task"}); err != nil || again.Name != "Forge" {
		t.Fatalf("respawn: %v %+v", err, again)
	}

	// The reaper notices an agent whose terminal went away.
	_ = exec.Command("tmux", "-L", rt.Socket, "kill-session", "-t", "="+sentry.Runtime).Run()
	srv.Reap(ctx)
	if s, _ := c.Get(ctx, string(sentry.ID)); s.Status != domain.StatusExited {
		t.Fatalf("reaper should mark exited, got %s", s.Status)
	}

	// Archiving a running agent stops it and hides it; it can be restored.
	again, _ := c.Get(ctx, "Forge")
	arch, err := c.Archive(ctx, string(again.ID), true)
	if err != nil || !arch.Archived || !arch.Terminated {
		t.Fatalf("archive: %v %+v", err, arch.Session)
	}
	if back, err := c.Archive(ctx, string(again.ID), false); err != nil || back.Archived {
		t.Fatalf("unarchive: %v", err)
	}
	// Deleting removes the record for good; a dirty worktree stays.
	del, err := c.Delete(ctx, string(forge.ID), true)
	if err != nil || del.WorktreeRemoved || !strings.Contains(del.WorktreeNote, "uncommitted") {
		t.Fatalf("delete: %v %+v", err, del)
	}
	if _, err := c.Get(ctx, string(forge.ID)); err == nil {
		t.Fatal("deleted agent still listed")
	}
	if _, err := os.Stat(forge.Worktree); err != nil {
		t.Fatal("dirty worktree was deleted")
	}
}
