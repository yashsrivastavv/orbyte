package tmux

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestQuote(t *testing.T) {
	if got := Quote(`it's "x"`); got != `'it'"'"'s "x"'` {
		t.Fatalf("got %s", got)
	}
}

func TestLifecycle(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	r := Runtime{Socket: fmt.Sprintf("orbyte-test-%d", time.Now().UnixNano())}
	name := SessionName("m-test")
	t.Cleanup(func() { exec.Command("tmux", "-L", r.Socket, "kill-server").Run() })

	if alive, err := r.Alive(ctx, name); err != nil || alive {
		t.Fatalf("before create: alive=%v err=%v", alive, err)
	}
	err := r.Create(ctx, name, t.TempDir(), map[string]string{"ORBYTE_SESSION_ID": "m-test"},
		[]string{"sh", "-c", `echo "id=$ORBYTE_SESSION_ID"; cat`})
	if err != nil {
		t.Fatal(err)
	}
	if alive, err := r.Alive(ctx, name); err != nil || !alive {
		t.Fatalf("after create: alive=%v err=%v", alive, err)
	}
	if err := r.Send(ctx, name, "hello 'orbyte'"); err != nil {
		t.Fatal(err)
	}
	var screen string
	for i := 0; i < 40; i++ {
		screen, _ = r.Capture(ctx, name)
		if strings.Contains(screen, "id=m-test") && strings.Count(screen, "hello 'orbyte'") >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(screen, "id=m-test") || !strings.Contains(screen, "hello 'orbyte'") {
		t.Fatalf("screen missing env or sent text:\n%s", screen)
	}
	if err := r.Kill(ctx, name); err != nil {
		t.Fatal(err)
	}
	if alive, err := r.Alive(ctx, name); err != nil || alive {
		t.Fatalf("after kill: alive=%v err=%v", alive, err)
	}
	if err := r.Kill(ctx, name); err != nil {
		t.Fatalf("second kill should be a no-op: %v", err)
	}
}

func TestSendMultiline(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	r := Runtime{Socket: fmt.Sprintf("orbyte-ml-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", r.Socket, "kill-server").Run() })
	name := SessionName("m-ml")
	if err := r.Create(ctx, name, t.TempDir(), nil, []string{"sh", "-c", "cat"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Send(ctx, name, "CI is failing on your MR #7.\n```\n--- FAIL: TestRefund\n```"); err != nil {
		t.Fatal(err)
	}
	var screen string
	for i := 0; i < 40; i++ {
		screen, _ = r.Capture(ctx, name)
		if strings.Contains(screen, "--- FAIL: TestRefund") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(screen, "CI is failing on your MR #7.") || !strings.Contains(screen, "--- FAIL: TestRefund") {
		t.Fatalf("multi-line paste missing:\n%s", screen)
	}
}

func TestComposer(t *testing.T) {
	screen := "● Done.\n\n> merge the PR\n\n" + strings.Repeat("─", 40) + "\n❯ merge the PR\n" + strings.Repeat("─", 40) + "\n  ⏵⏵ auto mode on (shift+tab to cycle)\n"
	box, ok := Composer(screen)
	if !ok || box != "merge the PR" {
		t.Fatalf("composer = %q %v", box, ok)
	}
	if !StillInComposer(screen, "merge the PR") {
		t.Error("should see unsent text")
	}
	empty := strings.Repeat("─", 40) + "\n❯ \n" + strings.Repeat("─", 40) + "\n"
	if StillInComposer(empty, "merge the PR") {
		t.Error("empty composer means it was sent")
	}
	if StillInComposer("no rules here", "x") {
		t.Error("no composer, nothing to retry")
	}
}

func TestMenuOnScreen(t *testing.T) {
	dialog := "│ Do you want to proceed?\n│ ❯ 1. Yes\n│   2. No\n"
	if !MenuOnScreen(dialog) {
		t.Fatal("permission dialog not seen")
	}
	if !MenuOnScreen("Which one?\n❯ 1. Postgres\n  2. SQLite\n") {
		t.Fatal("question menu not seen")
	}
	if MenuOnScreen("Not fixed?\n1. Connect to the VPN\n2. Run setup\n────\n❯ \n────") {
		t.Fatal("a numbered list without a highlight is not a menu")
	}
}
