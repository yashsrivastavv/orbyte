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

// SessionName is the tmux session used for an ORBYTE session id.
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
	if strings.Contains(msg, "can't find session") || strings.Contains(msg, "no server running") ||
		strings.Contains(msg, "error connecting to") {
		return false, nil
	}
	return false, err
}

// Send puts text into the session's active pane and presses Enter.
// Multi-line text is pasted through a tmux buffer with bracketed paste, so an
// agent like Claude Code receives it as one message instead of one per line.
func (r Runtime) Send(ctx context.Context, name, text string) error {
	target := "=" + name + ":"
	if !strings.Contains(text, "\n") {
		if _, err := r.run(ctx, "send-keys", "-t", target, "-l", "--", text); err != nil {
			return err
		}
	} else {
		buf := "orbyte-" + strings.TrimPrefix(name, "orbyte-")
		cmd := exec.CommandContext(ctx, "tmux", "-L", r.Socket, "load-buffer", "-b", buf, "-")
		cmd.Stdin = strings.NewReader(text)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("tmux load-buffer: %w: %s", err, strings.TrimSpace(string(out)))
		}
		if _, err := r.run(ctx, "paste-buffer", "-p", "-d", "-b", buf, "-t", target); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond): // let the app finish reading the paste
		}
	}
	_, err := r.run(ctx, "send-keys", "-t", target, "Enter")
	return err
}

// Capture returns the visible pane text, for previews and tests.
func (r Runtime) Capture(ctx context.Context, name string) (string, error) {
	return r.run(ctx, "capture-pane", "-p", "-J", "-S", "-200", "-t", "="+name+":")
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
