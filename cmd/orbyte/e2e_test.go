package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain also plays the agent: a stand-in for Claude Code that runs the
// hooks Orbyte put in its folder and draws a message box.
func TestMain(m *testing.M) {
	if os.Getenv("ORBYTE_E2E_AGENT") == "1" {
		standIn()
		return
	}
	os.Exit(m.Run())
}

func standIn() {
	hook := func(event string, payload map[string]any) {
		raw, _ := os.ReadFile(filepath.Join(".claude", "settings.local.json"))
		var s struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Command string
					Args    []string
				}
			}
		}
		_ = json.Unmarshal(raw, &s)
		for _, e := range s.Hooks[event] {
			for _, h := range e.Hooks {
				cmd := exec.Command(h.Command, h.Args...)
				if h.Args == nil {
					cmd = exec.Command("sh", "-c", h.Command)
				}
				in, _ := json.Marshal(payload)
				cmd.Stdin = bytes.NewReader(in)
				if out, err := cmd.CombinedOutput(); err != nil {
					fmt.Println("HOOK FAILED", event, err, string(out))
				}
			}
		}
	}
	rule := strings.Repeat("─", 40)
	box := func() { fmt.Printf("\n%s\n❯ \n%s\n", rule, rule) }
	hook("SessionStart", nil)
	fmt.Println("task:", strings.ReplaceAll(os.Args[len(os.Args)-1], "\n", " / "))
	box()
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" {
			continue
		}
		hook("UserPromptSubmit", map[string]any{"prompt": l})
		if l == "ask me" {
			hook("PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make"}})
			continue
		}
		fmt.Println("answer to", l)
		box()
		hook("Stop", nil)
	}
}

// The real orbyte, its own terminals, git worktrees and hooks, from starting
// an agent to finding it again after a restart. This is what runs natively on
// Windows.
func TestNativeEndToEnd(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("tmux is used here")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	root, err := os.MkdirTemp("", "oe2e") // short: sockets go in it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 20 && os.RemoveAll(root) != nil; i++ {
			time.Sleep(200 * time.Millisecond)
		}
	})
	bin := filepath.Join(root, "bin dir", "orbyte") // a space, as in C:\Users\First Last
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo := filepath.Join(root, "repo")
	os.MkdirAll(repo, 0o755)
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", a...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", a, out)
		}
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	self, _ := os.Executable()
	if strings.Contains(self, " ") {
		t.Skip("ORBYTE_AGENT_CMD is split at spaces")
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ORBYTE_") && !strings.HasPrefix(kv, "CLAUDE_") {
			env = append(env, kv)
		}
	}
	env = append(env, "ORBYTE_DATA_DIR="+filepath.Join(root, "data"), "ORBYTE_ADDR="+addr, "ORBYTE_RUNTIME=host", "ORBYTE_E2E_AGENT=1",
		"ORBYTE_AGENT_CMD="+self, "ORBYTE_CORE=0", "ORBYTE_NO_GH=1", "ORBYTE_UPDATE_CHECK=0", "ORBYTE_NOTIFY_DESKTOP=0",
		"CLAUDE_CONFIG_DIR="+filepath.Join(root, "claude"))
	logPath := filepath.Join(root, "daemon.log")
	logFile, _ := os.Create(logPath)
	defer logFile.Close()
	daemon := exec.Command(bin, "start")
	daemon.Env, daemon.Stdout, daemon.Stderr, daemon.Dir = env, logFile, logFile, root
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	go daemon.Wait()
	call := func(method, path string, body any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, "http://"+addr+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			return 0, map[string]any{"error": err.Error()}
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		out := map[string]any{}
		_ = json.Unmarshal(raw, &out)
		return res.StatusCode, out
	}
	fail := func(f string, a ...any) {
		t.Helper()
		raw, _ := os.ReadFile(logPath)
		t.Fatalf(f+"\n--- daemon log\n%s", append(a, string(raw))...)
	}
	until := func(what string, f func() bool) {
		t.Helper()
		for i := 0; i < 150; i++ {
			if f() {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		fail("timed out: %s", what)
	}
	until("the daemon answers", func() bool { c, _ := call("GET", "/api/v1/health", nil); return c == 200 })
	defer func() {
		call("POST", "/api/v1/shutdown", map[string]any{})
		time.Sleep(time.Second)
	}()

	code, s := call("POST", "/api/v1/sessions", map[string]any{"repo": repo, "prompt": "fix \"the\" bug & 100% of it"})
	if code >= 300 {
		fail("spawn: %d %v", code, s)
	}
	id := s["id"].(string)
	defer call("POST", "/api/v1/sessions/"+id+"/kill", map[string]any{})
	screen := func() string {
		_, x := call("GET", "/api/v1/sessions/"+id+"/screen", nil)
		str, _ := x["screen"].(string)
		return str
	}
	is := func(want string) func() bool {
		return func() bool {
			_, x := call("GET", "/api/v1/sessions/"+id, nil)
			return x["activity"] == want
		}
	}
	until("the task on screen", func() bool { return strings.Contains(screen(), `fix "the" bug & 100% of it`) })
	until("idle, from its hook", is("idle"))
	if code, out := call("POST", "/api/v1/sessions/"+id+"/send", map[string]any{"message": "hello from the app"}); code >= 300 {
		fail("send: %d %v", code, out)
	}
	until("the answer", func() bool { return strings.Contains(screen(), "answer to hello from the app") })
	until("idle again", is("idle"))
	if strings.Contains(screen(), "HOOK FAILED") {
		fail("a hook failed:\n%s", screen())
	}
	if code, st := call("GET", "/api/v1/stats", nil); code != 200 || st["processes"] == nil || st["processes"].(float64) < 1 {
		t.Errorf("stats: %d %v", code, st)
	}

	// Restart Orbyte: the agent goes on and is found again.
	call("POST", "/api/v1/restart", map[string]any{})
	time.Sleep(time.Second)
	until("the daemon is back", func() bool { c, _ := call("GET", "/api/v1/health", nil); return c == 200 })
	if code, out := call("POST", "/api/v1/sessions/"+id+"/send", map[string]any{"message": "ask me"}); code >= 300 {
		fail("send after the restart: %d %v", code, out)
	}
	until("needs you", is("blocked"))
	if code, out := call("POST", "/api/v1/sessions/"+id+"/kill", map[string]any{}); code >= 300 {
		fail("kill: %d %v", code, out)
	}
	until("ended", func() bool {
		_, x := call("GET", "/api/v1/sessions/"+id, nil)
		return x["terminated"] == true
	})
}
