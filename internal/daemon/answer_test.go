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

// fakeClaude draws Claude Code's message box, and on "ask" a permission
// dialog in its place (twice in a row on "ask2"), then reports each key.
const fakeClaude = `#!/bin/bash
# Like current Claude Code: arrow keys move the highlight, Enter picks it,
# Esc says no, and anything typed is added to the highlighted "Yes" as a note.
box() { printf '%s\n' '────────────────────────────────────────' '❯ ' '────────────────────────────────────────' '  ? for shortcuts'; }
draw() {
  clear
  printf '%s\n' '╭──────────────────────────────────────╮' "│ Bash command                         │" "│   rm -rf build/$1" '│                                      │' '│ Do you want to proceed?              │'
  opts=("Yes$note" "Yes, and don't ask again for rm" "No, and tell Claude what to do")
  for i in 0 1 2; do
    if [ $i -eq $cur ]; then m='❯'; else m=' '; fi
    printf '│ %s %d. %s\n' "$m" $((i+1)) "${opts[$i]}"
  done
  printf '%s\n' '╰──────────────────────────────────────╯' '  Enter to confirm · Esc to cancel'
}
dialog() {
  cur=0; note=""
  while true; do
    draw "$1"
    IFS= read -rsn1 k
    if [ "$k" = $'\e' ]; then
      read -rsn2 -t 1 rest  # whole seconds: macOS bash 3.2 rejects 0.05
      case "$rest" in
        '[A') [ $cur -gt 0 ] && cur=$((cur-1)); continue ;;
        '[B') [ $cur -lt 2 ] && cur=$((cur+1)); continue ;;
      esac
      clear; echo "answered $1: Esc"; box; return
    elif [ -z "$k" ]; then
      clear; echo "answered $1: $((cur+1))${note:+ note:$note}"; box; return
    elif [ "$k" = $'\x7f' ] || [ "$k" = $'\x08' ]; then
      note="${note%?}"; [ "$note" = "," ] && note=""
    else
      [ -z "$note" ] && note=","; note="$note$k"
    fi
  done
}
# Raw keys the whole time, as Claude Code's terminal is: otherwise keys that
# arrive while the dialog redraws meet the line editor, which eats Backspace
# itself (and the test flaked on busy machines).
stty -icanon -echo 2>/dev/null
clear; box
while IFS= read -r line; do
  case "$line" in
    ask) dialog one ;;
    ask2) dialog one; dialog two ;;
    *) clear; echo "got message: $line"; box ;;
  esac
done
`

func answerRig(t *testing.T) (*daemon.Server, client.Client, tmux.Runtime, lifecycle.Manager, domain.Session) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	script := filepath.Join(data, "claude.sh")
	os.WriteFile(script, []byte(fakeClaude), 0o755)
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-ans-%d", time.Now().UnixNano()), Settle: 80 * time.Millisecond}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	lc := lifecycle.Manager{Store: st}
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: session.Manager{Store: st, Lifecycle: lc,
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt, MaxLive: 3,
		Agent: claudecode.Adapter{Command: []string{"bash", script}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	s, err := c.Spawn(ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "start", Name: "Bolt"})
	if err != nil {
		t.Fatal(err)
	}
	waitScreen(t, rt, s.Runtime, "? for shortcuts")
	lc.ApplyActivity(ctx, s.ID, domain.ActivityIdle)
	return srv, c, rt, lc, s.Session
}

// tmuxType types a line into the fake agent as if Claude started a tool.
func tmuxType(t *testing.T, rt tmux.Runtime, name, line string) {
	t.Helper()
	exec.Command("tmux", "-L", rt.Socket, "send-keys", "-t", "="+name+":", "-l", line).Run()
	exec.Command("tmux", "-L", rt.Socket, "send-keys", "-t", "="+name+":", "Enter").Run()
}

func TestAnswerUsesTheMenuOnScreen(t *testing.T) {
	srv, c, rt, lc, s := answerRig(t)
	ctx := context.Background()

	// Nothing is asked: a late click is refused and nothing is typed.
	err := c.Answer(ctx, s.Name, "allow")
	if err == nil || !strings.Contains(err.Error(), "not asking anything") {
		t.Fatalf("answer with no menu: %v", err)
	}
	if scr, _ := rt.Screen(ctx, s.Runtime); strings.Contains(scr, "❯ 1") || strings.Contains(scr, "got message") {
		t.Fatalf("something was typed:\n%s", scr)
	}

	// "Always" finds this menu's own "don't ask again" option (2).
	tmuxType(t, rt, s.Runtime, "ask")
	waitScreen(t, rt, s.Runtime, "Do you want to proceed?")
	lc.ApplyHook(ctx, s.ID, domain.ActivityBlocked, "Wants to use Bash: rm -rf build/one")
	cur, _ := srv.Sessions.Store.Get(ctx, s.ID)
	srv.Sessions.WatchMenu(ctx, cur)
	cur, _ = srv.Sessions.Store.Get(ctx, s.ID)
	if cur.Menu == nil || len(cur.Menu.Options) != 3 || cur.Menu.Question != "Do you want to proceed?" {
		t.Fatalf("menu %+v", cur.Menu)
	}
	// A message now would be swallowed by the menu: refused.
	if _, err := c.Send(ctx, s.Name, "hello"); err == nil || !strings.Contains(err.Error(), "Choose one of its options") {
		t.Fatalf("send during a menu: %v", err)
	}
	if err := c.Answer(ctx, s.Name, "always"); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, rt, s.Runtime, "answered one: 2\n")
	time.Sleep(900 * time.Millisecond)
	cur, _ = srv.Sessions.Store.Get(ctx, s.ID)
	if cur.Menu != nil || cur.Activity != domain.ActivityActive {
		t.Fatalf("after answering: menu %+v activity %s", cur.Menu, cur.Activity)
	}

	// Two requests in a row: the second shows up as the open menu, and
	// "deny" picks its "No" option.
	tmuxType(t, rt, s.Runtime, "ask2")
	waitScreen(t, rt, s.Runtime, "build/one")
	lc.ApplyHook(ctx, s.ID, domain.ActivityBlocked, "Wants to use Bash")
	if err := c.Answer(ctx, s.Name, "allow"); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, rt, s.Runtime, "build/two")
	time.Sleep(900 * time.Millisecond)
	cur, _ = srv.Sessions.Store.Get(ctx, s.ID)
	if cur.Menu == nil || !cur.Activity.NeedsInput() {
		t.Fatalf("second request not seen: menu %+v activity %s", cur.Menu, cur.Activity)
	}
	if err := c.Answer(ctx, s.Name, "deny"); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, rt, s.Runtime, "answered two: 3")
	time.Sleep(900 * time.Millisecond)
	cur, _ = srv.Sessions.Store.Get(ctx, s.ID)
	if cur.Activity != domain.ActivityIdle {
		t.Fatalf("after no: %s", cur.Activity)
	}

	// Digits an older Orbyte typed into the highlighted "Yes" are deleted
	// before the answer, so they are not sent as a note.
	tmuxType(t, rt, s.Runtime, "ask")
	waitScreen(t, rt, s.Runtime, "Do you want to proceed?")
	exec.Command("tmux", "-L", rt.Socket, "send-keys", "-t", "="+s.Runtime+":", "-l", "11").Run()
	waitScreen(t, rt, s.Runtime, "Yes,11")
	lc.ApplyHook(ctx, s.ID, domain.ActivityBlocked, "Wants to use Bash")
	if err := c.Answer(ctx, s.Name, "allow"); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, rt, s.Runtime, "answered one: 1\n")
	time.Sleep(900 * time.Millisecond)

	// A digit key with no menu is refused too (never typed).
	if _, err := c.Keys(ctx, s.Name, "1"); err == nil {
		t.Fatal("digit without a menu")
	}
	// And a message goes through once nothing is asked.
	if _, err := c.Send(ctx, s.Name, "hello"); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, rt, s.Runtime, "got message: hello")
}

func TestMenuKeyMatchesWording(t *testing.T) {
	m := &domain.Asking{Options: []string{"Yes", "Yes, allow all edits during this session (shift+tab)", "No, and tell Claude what to do differently (esc)"}}
	for choice, want := range map[string]string{"allow": "1", "always": "2", "deny": "3", "2": "2"} {
		if k, _, err := session.MenuKey(m, choice); err != nil || k != want {
			t.Errorf("%s: %q %v", choice, k, err)
		}
	}
	// Current Claude Code: curly apostrophe, and two kinds of "always".
	curly := &domain.Asking{Options: []string{"Yes", "Yes, and don’t ask again for orbyte send commands in /home/x/communication-services",
		"Yes, allow reading from claude/ during this session", "No, and tell Claude what to do differently (esc)"}}
	for choice, want := range map[string]string{"allow": "1", "always": "2", "deny": "4"} {
		if k, _, err := session.MenuKey(curly, choice); err != nil || k != want {
			t.Errorf("curly %s: %q %v", choice, k, err)
		}
	}
	two := &domain.Asking{Options: []string{"Yes, proceed", "No, exit"}}
	if _, _, err := session.MenuKey(two, "always"); err == nil {
		t.Error("always on a yes/no menu")
	}
	if k, _, _ := session.MenuKey(two, "deny"); k != "2" {
		t.Errorf("deny: %s", k)
	}
	if _, _, err := session.MenuKey(two, "5"); err == nil {
		t.Error("option out of range")
	}
	// A numbered list in the agent's reply, above its message box, is no menu.
	rule := strings.Repeat("─", 40)
	reply := "Which approach do you prefer?\n1. Retry\n2. Queue\n" + rule + "\n❯ \n" + rule + "\n  ? for shortcuts\n"
	if session.OpenMenu(reply) != nil {
		t.Error("a list in a reply was taken for a menu")
	}
	// Claude Code's error with numbered steps and a question, but no
	// highlighted option, above a message box drawn with a no-break space.
	errScreen := "API Error: 407 Claude Gateway: no client certificate.\nNot fixed?\n1. Connect to the office network or VPN.\n2. Run setup again:\n" + rule + "\n❯\u00a0\n" + rule + "\n"
	if session.OpenMenu(errScreen) != nil {
		t.Error("an error's numbered steps were taken for a menu")
	}
	if session.OpenMenu("Not fixed?\n1. Connect to the VPN\n2. Run setup again\n") != nil {
		t.Error("a numbered list with no highlighted option was taken for a menu")
	}
}

func TestRestartKeepsTheAgent(t *testing.T) {
	srv, c, rt, _, s := answerRig(t)
	ctx := context.Background()
	tmuxType(t, rt, s.Runtime, "before restart")
	waitScreen(t, rt, s.Runtime, "got message: before restart")
	x, err := c.Restart(ctx, s.Name, false)
	if err != nil {
		t.Fatal(err)
	}
	if x.ID != s.ID || x.Activity != domain.ActivityStarting {
		t.Fatalf("%+v", x)
	}
	waitScreen(t, rt, s.Runtime, "? for shortcuts")
	if scr, _ := rt.Screen(ctx, s.Runtime); strings.Contains(scr, "before restart") {
		t.Fatalf("not restarted:\n%s", scr)
	}
	cur, _ := srv.Sessions.Store.Get(ctx, s.ID)
	if e := cur.Events[len(cur.Events)-1]; e.Text != "Restarted (conversation kept)" {
		t.Fatalf("event %+v", e)
	}
}
