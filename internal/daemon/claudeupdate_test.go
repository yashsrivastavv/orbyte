package daemon

import (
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
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"2.1.345", "2.1.340", true}, {"2.1.340", "2.1.345", false}, {"2.10.0", "2.9.9", true}, {"2.1.0", "2.1.0", false}, {"x", "1.0.0", false}} {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newer(%s,%s)=%v", c.a, c.b, got)
		}
	}
}

// The card shows the installed and newest versions, and Update runs
// `claude update` and shows the new version.
func TestClaudeCodeUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("it runs shell scripts")
	}
	dir := t.TempDir()
	ver := filepath.Join(dir, "ver")
	os.WriteFile(ver, []byte("2.1.340"), 0o644)
	bin := filepath.Join(dir, "claude")
	os.WriteFile(bin, []byte(`#!/bin/sh
case "$1" in
--version) echo "$(cat `+ver+`) (Claude Code)";;
update) echo "Checking for updates..."; echo "2.1.345" > `+ver+`; echo "Successfully updated";;
esac
`), 0o755)
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"name":"@anthropic-ai/claude-code","version":"2.1.345"}`))
	}))
	defer reg.Close()
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		AgentUpdates: []*claudeUpdater{{info: ClaudeCodeInfo{ID: "claude", Label: "Claude Code"}, bin: func() string { return bin }, latestURL: reg.URL, client: reg.Client(),
			updateArgs: func(b string) []string { return []string{b, "update"} }}}}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	get := func(q string) ClaudeCodeInfo {
		resp, err := http.Get(ts.URL + "/api/v1/claude-code" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var i ClaudeCodeInfo
		json.NewDecoder(resp.Body).Decode(&i)
		return i
	}
	i := get("")
	if i.Installed != "2.1.340" || i.Latest != "2.1.345" || !i.Available {
		t.Fatalf("check: %+v", i)
	}
	resp, err := http.Post(ts.URL+"/api/v1/claude-code/update", "application/json", nil)
	if err != nil || resp.StatusCode != 202 {
		t.Fatalf("update: %v %v", err, resp.Status)
	}
	deadline := time.Now().Add(5 * time.Second)
	for i = get(""); i.State == "updating" && time.Now().Before(deadline); i = get("") {
		time.Sleep(20 * time.Millisecond)
	}
	if i.State != "updated" || i.Installed != "2.1.345" || i.Available || !strings.Contains(i.Message, "2.1.345") {
		t.Fatalf("after update: %+v", i)
	}

	// A registry it cannot reach is reported, not mistaken for "up to date".
	s.AgentUpdates[0].latestURL = "http://127.0.0.1:1/x"
	if i := s.AgentUpdates[0].check(context.Background(), true); i.CheckError == "" {
		t.Fatalf("want a check error: %+v", i)
	}
}

func TestCodexUpdateCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("it runs shell scripts")
	}
	dir := t.TempDir()
	cask := filepath.Join(dir, "Caskroom", "codex", "0.5", "codex")
	os.MkdirAll(filepath.Dir(cask), 0o755)
	os.WriteFile(cask, []byte("#!/bin/sh\n"), 0o755)
	link := filepath.Join(dir, "codex")
	os.Symlink(cask, link)
	if got := strings.Join(codexUpdate(link), " "); got != "brew upgrade --cask codex" {
		t.Fatalf("cask: %s", got)
	}
	if got := strings.Join(codexUpdate("/usr/local/lib/node_modules/.bin/codex"), " "); got != "npm install -g @openai/codex@latest" {
		t.Fatalf("npm: %s", got)
	}
}
