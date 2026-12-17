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

// fakeTUI stands in for a CLI with no hooks (OpenCode here): it draws a
// prompt, and for each line it gets shows "thinking" for a moment, then an
// answer, then the prompt again.
const fakeTUI = `#!/bin/bash
stty -icanon -echo 2>/dev/null
sleep 0.5
printf 'opencode 1.0  ~ ready\n> '
while IFS= read -r line; do
  [ -z "$line" ] && continue
  printf '\n'
  for i in 1 2 3; do printf 'thinking %d\n' $i; sleep 0.4; done
  printf 'got: %.60s\n> ' "$line"
done
`

func TestTerminalAgentIsTypedToAndFollowed(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	bin := filepath.Join(data, "fake-opencode")
	os.WriteFile(bin, []byte(fakeTUI), 0o755)
	t.Setenv("ORBYTE_OPENCODE_CMD", bin)
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-term-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
			Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
			Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	repo := gitRepo(t)

	// Not installed: a clear error, nothing started.
	if _, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "x", Agent: "grok"}); err == nil || !strings.Contains(err.Error(), "Grok Build is not installed") {
		t.Fatalf("grok without the CLI: %v", err)
	}

	s, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Prompt: "Normalise mobile numbers", Agent: "opencode"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Agent != domain.AgentOpenCode || s.FirstMessage == "" || s.Model != "" {
		t.Fatalf("spawned %+v", s)
	}
	waitScreen(t, rt, s.Runtime, "ready")
	t0 := time.Now()
	srv.WatchTerminals(ctx, t0) // first look
	if cur, _ := st.Get(ctx, s.ID); cur.FirstMessage == "" {
		t.Fatal("typed before the CLI had settled")
	}
	srv.WatchTerminals(ctx, t0.Add(4*time.Second))
	cur, _ := st.Get(ctx, s.ID)
	if cur.FirstMessage != "" || cur.Activity != domain.ActivityActive {
		t.Fatalf("first message not sent: pending=%v activity=%s", cur.FirstMessage != "", cur.Activity)
	}
	screen := waitScreen(t, rt, s.Runtime, "got: ")
	if !strings.Contains(screen, "got: You are") {
		t.Fatalf("the role should come first in one message:\n%s", screen)
	}

	// Quiet for longer than termDone: its turn is over.
	srv.WatchTerminals(ctx, time.Now())
	srv.WatchTerminals(ctx, time.Now().Add(9*time.Second))
	if cur, _ = st.Get(ctx, s.ID); cur.Activity != domain.ActivityIdle {
		t.Fatalf("after going still: %s", cur.Activity)
	}
	// You send it something: working while the screen moves, done after.
	if _, err := c.Send(ctx, s.Name, "and add tests"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	srv.WatchTerminals(ctx, time.Now())
	if cur, _ = st.Get(ctx, s.ID); cur.Activity != domain.ActivityActive {
		t.Fatalf("while thinking: %s", cur.Activity)
	}
	waitScreen(t, rt, s.Runtime, "got: and add tests")
	srv.WatchTerminals(ctx, time.Now())
	srv.WatchTerminals(ctx, time.Now().Add(9*time.Second))
	if cur, _ = st.Get(ctx, s.ID); cur.Activity != domain.ActivityIdle {
		t.Fatalf("after the answer: %s", cur.Activity)
	}
	// The chat explains itself.
	resp, err := ts.Client().Get(ts.URL + "/api/v1/sessions/" + string(s.ID) + "/chat")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "OpenCode keeps no conversation") {
		t.Fatalf("chat: %s", b)
	}
}
