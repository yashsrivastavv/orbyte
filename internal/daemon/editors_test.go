package daemon

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

// "Open in VS Code" runs the editor on the agent's own folder, and nothing else.
func TestOpenInEditor(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS opens the real app bundle")
	}
	ctx := context.Background()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	got := filepath.Join(dir, "opened.txt")
	os.WriteFile(filepath.Join(bin, "code"), []byte("#!/bin/sh\necho \"$@\" > "+got+"\n"), 0o755)
	term := filepath.Join(dir, "term.txt")
	os.WriteFile(filepath.Join(bin, "gnome-terminal"), []byte("#!/bin/sh\necho \"$@\" > "+term+"\n"), 0o755)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("HOME", dir)

	wt := filepath.Join(dir, "wt")
	os.MkdirAll(wt, 0o755)
	st, _ := store.OpenFile(filepath.Join(dir, "s.json"))
	st.Create(ctx, domain.Session{ID: "a", Name: "Forge", Worktree: wt, RepoPath: wt})
	st.Create(ctx, domain.Session{ID: "c", Name: "Core", Role: domain.RoleCore, Resident: true, Worktree: wt, RepoPath: wt})
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: session.Manager{Store: st}}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	postTo := func(who, body string) int {
		req, _ := http.NewRequest("POST", ts.URL+"/api/v1/sessions/"+who+"/open", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	post := func(body string) int { return postTo("Forge", body) }

	found := false
	for _, e := range installedEditors() {
		found = found || e.ID == "vscode"
	}
	if !found {
		t.Fatal("VS Code on PATH was not found")
	}
	if code := post(`{"editor":"vscode"}`); code != 200 {
		t.Fatalf("open: %d", code)
	}
	for i := 0; i < 50; i++ {
		if b, err := os.ReadFile(got); err == nil {
			if strings.TrimSpace(string(b)) != wt {
				t.Fatalf("opened %q, want %q", b, wt)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(got); err != nil {
		t.Fatal("the editor was not run")
	}
	if code := post(`{"editor":"terminal"}`); code != 200 {
		t.Fatalf("terminal: %d", code)
	}
	for i := 0; i < 50; i++ {
		if b, err := os.ReadFile(term); err == nil {
			if strings.TrimSpace(string(b)) != "--working-directory="+wt {
				t.Fatalf("terminal got %q", b)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(term); err != nil {
		t.Fatal("the terminal was not run")
	}
	if code := postTo("Core", `{"editor":"vscode"}`); code != 400 {
		t.Fatalf("Core has no folder to open, got %d", code)
	}
	for _, bad := range []string{`{"editor":"rm"}`, `{"editor":""}`, `{"editor":"intellij"}`} {
		if code := post(bad); code != 400 {
			t.Fatalf("%s: %d, want 400", bad, code)
		}
	}
}
