package ptyhost

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The test binary plays the host and the agent too.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "pty-host" {
		if Run(os.Args[2], os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		agent()
		return
	}
	os.Exit(m.Run())
}

// agent echoes what it is told, a line at a time.
func agent() {
	fmt.Printf("ready %s %s\r\n", os.Getenv("ORBYTE_TEST"), strings.Join(os.Args[2:], "|"))
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		switch l := strings.TrimSpace(sc.Text()); {
		case l == "quit":
			return
		case l == "child":
			c := exec.Command(os.Args[0], "agent", "a child")
			in, _ := c.StdinPipe()
			_ = c.Start()
			fmt.Println("started", c.Process.Pid)
			_ = in
		default:
			fmt.Println("\x1b[2mgot\x1b[0m", l, "✓")
		}
	}
}

func testRuntime(t *testing.T) Runtime {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("tmux is used here")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "ob") // t.TempDir is too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return Runtime{Dir: dir, Exe: exe, Settle: 50 * time.Millisecond}
}

func waitScreen(t *testing.T, r Runtime, name, want string) string {
	t.Helper()
	var s string
	for i := 0; i < 100; i++ {
		s, _ = r.Capture(context.Background(), name)
		if strings.Contains(s, want) {
			return s
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("no %q on the screen:\n%s", want, s)
	return ""
}

func TestHost(t *testing.T) {
	r, ctx := testRuntime(t), context.Background()
	if ok, err := r.Alive(ctx, "a"); ok || err != nil {
		t.Fatal("before it starts:", ok, err)
	}
	work := t.TempDir()
	tricky := "two words \"quoted\" & echo no %PATH% \\ é\nsecond line"
	if err := r.Create(ctx, "a", work, map[string]string{"ORBYTE_TEST": "env-ok"}, []string{r.Exe, "agent", tricky}); err != nil {
		t.Fatal(err)
	}
	defer r.Kill(ctx, "a")
	waitScreen(t, r, "a", "ready env-ok two words \"quoted\" & echo no %PATH% \\ é")
	if err := r.Create(ctx, "a", work, nil, []string{r.Exe, "agent"}); err == nil {
		t.Error("a second terminal of the same name must be refused")
	}
	if err := r.Send(ctx, "a", "hello there"); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, r, "a", "got hello there ✓")
	if s, err := r.StyledScreen(ctx, "a"); err != nil || !strings.Contains(s, "\x1b[") {
		t.Errorf("no styles: %q %v", s, err)
	}
	if at, err := r.LastInput(ctx, "a"); err != nil || !at.IsZero() {
		t.Errorf("nobody is attached: %v %v", at, err)
	}
	if err := r.Keys(ctx, "a", "x"); err == nil {
		t.Error("only menu keys may be pressed")
	}
	pids, err := r.PanePIDs(ctx)
	if err != nil || pids["a"] == 0 {
		t.Errorf("%v %v", pids, err)
	}
	if err := r.Send(ctx, "a", "quit"); err != nil && !errorsIsGone(err) {
		t.Error(err)
	}
	for i := 0; ; i++ {
		if ok, err := r.Alive(ctx, "a"); !ok && err == nil {
			break
		}
		if i > 50 {
			t.Fatal("still there after the agent quit")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func errorsIsGone(err error) bool { return err != nil && strings.Contains(err.Error(), "not running") }

// Killing ends the agent, and on Windows what it started too.
func TestKill(t *testing.T) {
	r, ctx := testRuntime(t), context.Background()
	if err := r.Create(ctx, "k", t.TempDir(), nil, []string{r.Exe, "agent"}); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, r, "k", "ready")
	if err := r.Send(ctx, "k", "child"); err != nil {
		t.Fatal(err)
	}
	s := waitScreen(t, r, "k", "started ")
	var child int
	fmt.Sscanf(s[strings.Index(s, "started ")+8:], "%d", &child)
	if err := r.Kill(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Alive(ctx, "k"); ok || err != nil {
		t.Errorf("%v %v", ok, err)
	}
	if err := r.Kill(ctx, "k"); err != nil {
		t.Errorf("killing it again: %v", err)
	}
	if runtime.GOOS == "windows" {
		time.Sleep(time.Second)
		if p, err := os.FindProcess(child); err == nil {
			out, _ := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", child), "/NH").Output()
			if strings.Contains(string(out), fmt.Sprint(child)) {
				t.Errorf("the child is still running: %s", out)
				p.Kill()
			}
		}
	}
}

func TestStartErrors(t *testing.T) {
	r, ctx := testRuntime(t), context.Background()
	err := r.Create(ctx, "e", t.TempDir(), nil, []string{"no-such-agent"})
	if err == nil || !strings.Contains(err.Error(), "no-such-agent") {
		t.Errorf("%v", err)
	}
	if ok, err := r.Alive(ctx, "e"); ok || err != nil {
		t.Errorf("%v %v", ok, err)
	}
	if err := r.Create(ctx, "../x", t.TempDir(), nil, []string{r.Exe, "agent"}); err == nil {
		t.Error("a name must stay in the folder")
	}
	// A socket left by a host that was killed is not a running agent.
	os.WriteFile(filepath.Join(r.Dir, "stale.sock"), nil, 0o600)
	if ok, _ := r.Alive(ctx, "stale"); ok {
		t.Error("stale")
	}
}

// An attached terminal gets the screen, types, and sets the size.
func TestAttach(t *testing.T) {
	r, ctx := testRuntime(t), context.Background()
	if err := r.Create(ctx, "v", t.TempDir(), nil, []string{r.Exe, "agent"}); err != nil {
		t.Fatal(err)
	}
	defer r.Kill(ctx, "v")
	waitScreen(t, r, "v", "ready")
	c, err := r.dial(ctx, "v")
	if err != nil {
		t.Fatal(err)
	}
	json.NewEncoder(c).Encode(request{Op: "attach", Cols: 100, Rows: 30})
	buf := make([]byte, 64<<10)
	n, err := c.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "ready") {
		t.Fatalf("%q %v", buf[:n], err)
	}
	writeFrame(c, frameInput, []byte("typed by hand\r"))
	waitScreen(t, r, "v", "got typed by hand ✓")
	if at, err := r.LastInput(ctx, "v"); err != nil || time.Since(at) > time.Minute {
		t.Errorf("%v %v", at, err)
	}
	c.Close()
	for i := 0; ; i++ {
		if at, _ := r.LastInput(ctx, "v"); at.IsZero() {
			break
		}
		if i > 50 {
			t.Fatal("still attached")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
