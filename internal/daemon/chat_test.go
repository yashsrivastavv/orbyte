package daemon_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/client"
	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/usage"
)

func TestChatViewReadsTheTranscript(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	claude := filepath.Join(data, "claude")
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), ClaudeDir: claude,
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	wt := filepath.Join(data, "wt", "s1")
	os.MkdirAll(wt, 0o700)
	rec := domain.Session{ID: "s1", Name: "Anvil", Role: domain.RoleDev, Worktree: wt, Prompt: "Space theme", CreatedAt: time.Now(), Activity: domain.ActivityActive}
	rec.AddEvent("spawn", "Plan P-1", "Space theme")
	rec.AddEvent("message", "Lens", "Please rename the card")
	if err := st.Create(ctx, rec); err != nil {
		t.Fatal(err)
	}

	got, err := c.Chat(ctx, "Anvil", -1, -1)
	if err != nil || len(got.Items) != 0 || got.Note == "" {
		t.Fatalf("before Claude starts: %+v %v", got, err)
	}

	// Claude Code writes its transcript where it always does for this folder.
	dir := usage.ProjectDir(claude, wt)
	os.MkdirAll(dir, 0o700)
	tr := filepath.Join(dir, "abc.jsonl")
	os.WriteFile(tr, []byte(`{"type":"user","message":{"content":"Space theme"}}
{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"On it."}]}}
{"type":"user","message":{"content":"Please rename the card"}}
{"type":"user","message":{"content":"looks good, ship it"}}
`), 0o600)
	got, err = c.Chat(ctx, "Anvil", -1, -1)
	if err != nil || len(got.Items) != 4 {
		t.Fatalf("chat %+v %v", got, err)
	}
	// "looks good, ship it" was not sent through Orbyte: it was typed in the
	// agent's own terminal, and is never put in your mouth.
	for i, from := range map[int]string{0: "Plan P-1", 2: "Lens", 3: "Terminal"} {
		if got.Items[i].From != from {
			t.Fatalf("item %d from %q, want %q", i, got.Items[i].From, from)
		}
	}
	if same, _ := c.Chat(ctx, "Anvil", got.Gen, got.Rev); !same.Same {
		t.Fatal("an unchanged transcript should answer same")
	}

	// A hook names the transcript; a path outside ~/.claude is ignored.
	if err := c.HookFull(ctx, "s1", "claude-code", "stop", "/etc/passwd.jsonl", nil); err != nil {
		t.Fatal(err)
	}
	if x, _ := c.Get(ctx, "s1"); x.Transcript != "" {
		t.Fatalf("outside transcript stored: %q", x.Transcript)
	}
	if err := c.HookFull(ctx, "s1", "claude-code", "stop", tr, nil); err != nil {
		t.Fatal(err)
	}
	if x, _ := c.Get(ctx, "s1"); filepath.Base(x.Transcript) != "abc.jsonl" {
		t.Fatalf("transcript = %q", x.Transcript)
	}
}
