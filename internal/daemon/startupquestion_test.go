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

const mcpOne = ` New MCP server found in .mcp.json: code-review-graph

 MCP servers may execute code or access system resources.

 ❯ 1. Use this and all future MCP servers in this project
   2. Use this MCP server
   3. Continue without using this MCP server

 Enter to confirm · Esc to reject all`

const mcpMany = ` 2 new MCP servers found in .mcp.json
 Select any you wish to enable.

 ❯ [✔] code-review-graph
   [✔] linear

 Space to select · Enter to confirm · Esc to reject all`

// Claude Code can ask about a repository's MCP servers after its
// SessionStart hook ran, when the agent already counts as idle.
func TestStartupMCPQuestionNeedsYou(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	for name, c := range map[string]struct{ screen, attention string }{
		"one server":   {mcpOne, "code-review-graph"},
		"many servers": {mcpMany, "2 new MCP servers found"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			data := t.TempDir()
			os.WriteFile(filepath.Join(data, "screen"), []byte(c.screen), 0o644)
			bin := filepath.Join(data, "fake-claude")
			os.WriteFile(bin, []byte("#!/bin/bash\nstty -icanon -echo 2>/dev/null\nclear; cat '"+data+"/screen'\nIFS= read -rsn1 k\necho \"$k\" > '"+data+"/key'\nclear; printf '> '; exec cat\n"), 0o755)
			st, _ := store.OpenFile(filepath.Join(data, "s.json"))
			rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-mcp-%d", time.Now().UnixNano())}
			t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
			srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
					Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
					Agent: claudecode.Adapter{Command: []string{bin}}, OrbyteBin: "/x/orbyte"}}
			ts := httptest.NewServer(srv.Handler())
			defer ts.Close()
			cl := client.Client{Base: ts.URL, HTTP: ts.Client()}
			s, err := cl.Spawn(ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "Build the page"})
			if err != nil {
				t.Fatal(err)
			}
			waitScreen(t, rt, s.Runtime, "Esc to reject all")
			st.Update(ctx, s.ID, func(x *domain.Session) error { x.Activity = domain.ActivityIdle; return nil })

			// A message must not press Enter on the highlighted option.
			if _, err := cl.Send(ctx, s.Name, "here is the contract"); err == nil {
				t.Fatal("typed a message into the question")
			}
			srv.Reap(ctx)
			cur, _ := st.Get(ctx, s.ID)
			if cur.Status() != domain.StatusNeedsInput || !strings.Contains(cur.Attention, c.attention) {
				t.Fatalf("%s %q", cur.Status(), cur.Attention)
			}
			if _, err := os.Stat(filepath.Join(data, "key")); err == nil {
				t.Fatal("something answered the question")
			}
		})
	}
}
