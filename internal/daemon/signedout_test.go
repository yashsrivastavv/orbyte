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

// A Claude whose sign-in has expired answers every message with the error
// Claude Code prints then.
const fakeSignedOut = `#!/bin/bash
stty -icanon -echo 2>/dev/null
printf '> '
while IFS= read -r line; do
  [ -z "$line" ] && continue
  printf '\n  ⎿  API Error: 401 {"type":"error","error":{"type":"authentication_error","message":"OAuth token has expired."}} · Please run /login\n> '
done
`

func TestSignedOutAgentNeedsYou(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	bin := filepath.Join(data, "fake-claude")
	os.WriteFile(bin, []byte(fakeSignedOut), 0o755)
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-signed-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
			Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
			Agent: claudecode.Adapter{Command: []string{bin}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	s, err := c.Spawn(ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "Normalise mobile numbers"})
	if err != nil {
		t.Fatal(err)
	}
	waitScreen(t, rt, s.Runtime, ">")
	if _, err := c.Send(ctx, s.Name, "carry on"); err != nil {
		t.Fatal(err)
	}
	st.Update(ctx, s.ID, func(x *domain.Session) error { x.Activity = domain.ActivityActive; return nil })
	waitScreen(t, rt, s.Runtime, "Please run /login")

	srv.Reap(ctx)
	cur, _ := st.Get(ctx, s.ID)
	if cur.Status() != domain.StatusNeedsInput || !strings.Contains(cur.Attention, "signed out") {
		t.Fatalf("after the sign-in error: %s %q", cur.Status(), cur.Attention)
	}
	// Signed in and told to carry on: the old line on screen does not bring it back.
	st.Update(ctx, s.ID, func(x *domain.Session) error { x.Activity = domain.ActivityActive; x.Attention = ""; return nil })
	srv.Reap(ctx)
	if cur, _ = st.Get(ctx, s.ID); cur.Status() == domain.StatusNeedsInput {
		t.Fatalf("flagged the same error twice: %q", cur.Attention)
	}
}
