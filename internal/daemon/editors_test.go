package daemon

import (
	"bytes"
	"context"
	"encoding/json"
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
	if runtime.GOOS == "windows" {
		t.Skip("it runs shell scripts")
	}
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
	for _, e := range (&Server{}).installedEditors() {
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

// The menu shows the app's own icon: its .desktop entry names it, the icon
// theme has it.
func TestEditorIconFromDesktopEntry(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux desktop entries")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "code"), []byte("#!/bin/sh\n"), 0o755)
	share := filepath.Join(dir, "share")
	os.MkdirAll(filepath.Join(share, "applications"), 0o755)
	os.WriteFile(filepath.Join(share, "applications", "code.desktop"), []byte("[Desktop Entry]\nName=Visual Studio Code\nIcon=vscode-test\n[Desktop Action new]\nIcon=wrong\n"), 0o644)
	svg := filepath.Join(share, "icons", "hicolor", "scalable", "apps", "vscode-test.svg")
	os.MkdirAll(filepath.Dir(svg), 0o755)
	os.WriteFile(svg, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"/>`), 0o644)
	t.Setenv("PATH", bin)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "nothing"))
	t.Setenv("XDG_DATA_DIRS", share)

	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DataDir: dir}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/v1/editors")
	if err != nil {
		t.Fatal(err)
	}
	var list []EditorInfo
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	var vs *EditorInfo
	for i := range list {
		if list[i].ID == "vscode" {
			vs = &list[i]
		}
	}
	if vs == nil || vs.Icon != "/api/v1/editors/vscode/icon" {
		t.Fatalf("editors: %+v", list)
	}
	resp, err = http.Get(ts.URL + vs.Icon)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(string(body), "<svg") {
		t.Fatalf("icon: %d %q %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if resp, _ := http.Get(ts.URL + "/api/v1/editors/zed/icon"); resp.StatusCode != 404 {
		t.Fatalf("no icon should be 404, got %d", resp.StatusCode)
	}
}
