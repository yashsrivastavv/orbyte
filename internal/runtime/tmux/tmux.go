// Package tmux runs each agent in its own detached tmux session on a private
// socket ("orbyte"), so it never mixes with the user's own tmux sessions.
package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Runtime talks to one tmux server socket.
type Runtime struct {
	// Settle is how long to wait for the app to take in a paste (default 300ms).
	Settle time.Duration
	Socket string // tmux -L name
}

// New returns a runtime on ORBYTE_TMUX_SOCKET, or "orbyte".
func New() Runtime {
	s := os.Getenv("ORBYTE_TMUX_SOCKET")
	if s == "" {
		s = "orbyte"
	}
	return Runtime{Socket: s}
}

// SessionName is the tmux session used for an Orbyte session id.
func SessionName(id string) string { return "orbyte-" + id }

func (r Runtime) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "tmux", append([]string{"-L", r.Socket}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("tmux %s: %w: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// Quote makes s safe as one word in a POSIX shell command.
func Quote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// Create starts argv in a new detached session rooted at dir.
func (r Runtime) Create(ctx context.Context, name, dir string, env map[string]string, argv []string) error {
	if len(argv) == 0 {
		return errors.New("tmux: empty command")
	}
	args := []string{"new-session", "-d", "-s", name, "-c", dir, "-x", "220", "-y", "50"}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+env[k])
	}
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = Quote(a)
	}
	args = append(args, strings.Join(quoted, " "))
	_, err := r.run(ctx, args...)
	return err
}

// Alive probes a session. alive=false with err=nil means the session is
// confirmed gone. A non-nil err means the probe itself failed (unknown).
func (r Runtime) Alive(ctx context.Context, name string) (bool, error) {
	_, err := r.run(ctx, "has-session", "-t", "="+name)
	if err == nil {
		return true, nil
	}
	msg := err.Error()
	// "no current target": the server is shutting down after its last
	// session ended, so that session is gone too.
	if strings.Contains(msg, "can't find session") || strings.Contains(msg, "no server running") ||
		strings.Contains(msg, "error connecting to") || strings.Contains(msg, "no current target") {
		return false, nil
	}
	return false, err
}

// Send types text into the agent and submits it. Text always goes in as a
// bracketed paste, so newlines stay inside one message. Claude Code ignores an
// Enter that arrives while it is still taking in a paste, so after pressing
// Enter Orbyte looks at the composer: if the text is still sitting there
// unsent, it presses Enter again.
func (r Runtime) Send(ctx context.Context, name, text string) error {
	target := "=" + name + ":"
	buf := "orbyte-" + strings.TrimPrefix(name, "orbyte-")
	cmd := exec.CommandContext(ctx, "tmux", "-L", r.Socket, "load-buffer", "-b", buf, "-")
	cmd.Stdin = strings.NewReader(text)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("tmux load-buffer: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if _, err := r.run(ctx, "paste-buffer", "-p", "-d", "-b", buf, "-t", target); err != nil {
		return err
	}
	for attempt := 0; attempt < 3; attempt++ {
		if err := sleep(ctx, r.settle()); err != nil {
			return err
		}
		if _, err := r.run(ctx, "send-keys", "-t", target, "Enter"); err != nil {
			return err
		}
		if err := sleep(ctx, r.settle()+200*time.Millisecond); err != nil {
			return err
		}
		screen, err := r.Capture(ctx, name)
		if err != nil || !StillInComposer(screen, text) {
			return nil
		}
	}
	return nil
}

// Keys presses one of a small set of keys, used to answer Claude Code's
// permission and choice menus from the UI.
func (r Runtime) Keys(ctx context.Context, name, key string) error {
	allowed := map[string]bool{"Escape": true, "Enter": true, "Up": true, "Down": true, "Left": true, "Right": true, "Tab": true, "BTab": true, "s": true}
	for d := '1'; d <= '9'; d++ {
		allowed[string(d)] = true
	}
	if !allowed[key] {
		return fmt.Errorf("key %q is not allowed", key)
	}
	_, err := r.run(ctx, "send-keys", "-t", "="+name+":", key)
	return err
}

func (r Runtime) settle() time.Duration {
	if r.Settle > 0 {
		return r.Settle
	}
	return 300 * time.Millisecond
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// Composer returns the text inside Claude Code's input box: the lines between
// the last two horizontal rules on screen, with the prompt marker removed.
func Composer(screen string) (string, bool) {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	var rules []int
	for i, l := range lines {
		if IsRule(l) {
			rules = append(rules, i)
		}
	}
	if len(rules) < 2 {
		return "", false
	}
	a, b := rules[len(rules)-2], rules[len(rules)-1]
	var out []string
	for _, l := range lines[a+1 : b] {
		l = strings.TrimSpace(l)
		l = strings.TrimPrefix(l, "❯")
		l = strings.TrimPrefix(l, ">")
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, " "), true
}

// StillInComposer reports whether text that was just sent is still waiting
// in the input box.
func StillInComposer(screen, text string) bool {
	box, ok := Composer(screen)
	if !ok || box == "" {
		return false
	}
	want := strings.Join(strings.Fields(text), " ")
	if len(want) > 24 {
		want = want[:24]
	}
	got := strings.Join(strings.Fields(box), " ")
	return want != "" && (strings.HasPrefix(got, want) || strings.Contains(got, "[Pasted text"))
}

// IsRule reports whether a line is a horizontal box-drawing rule.
func IsRule(l string) bool {
	l = strings.TrimSpace(l)
	if len([]rune(l)) < 10 {
		return false
	}
	for _, r := range l {
		// Box drawing and block elements (─ ━ ═ ▔ ▁ …), or plain dashes.
		if !(r >= 0x2500 && r <= 0x259F) && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// Capture returns the visible pane text, for previews and tests.
func (r Runtime) Capture(ctx context.Context, name string) (string, error) {
	return r.run(ctx, "capture-pane", "-p", "-J", "-S", "-200", "-t", "="+name+":")
}

// Screen returns only what is visible in the pane now, without scrollback:
// a menu that was answered and scrolled away is not on it.
func (r Runtime) Screen(ctx context.Context, name string) (string, error) {
	return r.run(ctx, "capture-pane", "-p", "-J", "-t", "="+name+":")
}

// Kill ends the session. Killing a session that is already gone is not an error.
func (r Runtime) Kill(ctx context.Context, name string) error {
	alive, err := r.Alive(ctx, name)
	if err == nil && !alive {
		return nil
	}
	_, err = r.run(ctx, "kill-session", "-t", "="+name)
	return err
}

// AttachArgv is the command a user runs to watch or take over a session.
func (r Runtime) AttachArgv(name string) []string {
	return []string{"tmux", "-L", r.Socket, "attach-session", "-t", "=" + name}
}
