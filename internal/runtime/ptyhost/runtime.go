package ptyhost

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
)

// Runtime starts hosts and talks to them. It does what tmux.Runtime does.
type Runtime struct {
	Dir string // where the sockets are
	Exe string // the orbyte binary that runs `pty-host`
	// Settle is how long to wait for the app to take in a paste (default 300ms).
	Settle time.Duration
}

// New keeps its sockets in dataDir/pty, or, where that path is too long for
// a socket (about 100 characters), in a private temporary folder.
func New(dataDir, exe string) Runtime {
	dir := filepath.Join(dataDir, "pty")
	if len(dir) > 70 {
		sum := sha256.Sum256([]byte(dir))
		dir = filepath.Join(os.TempDir(), "orbyte-"+hex.EncodeToString(sum[:6]))
	}
	return Runtime{Dir: dir, Exe: exe}
}

const wait = 15 * time.Second // for one answer from a host

func (r Runtime) path(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\:`) || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("invalid terminal name %q", name)
	}
	return socketPath(r.Dir, name), nil
}

// errGone means the host, and so the agent, is not running.
var errGone = errors.New("the agent's terminal is not running")

func (r Runtime) dial(ctx context.Context, name string) (net.Conn, error) {
	p, err := r.path(name)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil, errGone
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "unix", p)
	if err != nil {
		if refused(err) {
			_ = os.Remove(p) // left by a host that was killed, or a restart of the computer
			return nil, errGone
		}
		return nil, err
	}
	return c, nil
}

func refused(err error) bool {
	const wsaConnRefused = syscall.Errno(10061)
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, wsaConnRefused) || errors.Is(err, fs.ErrNotExist)
}

func (r Runtime) ask(ctx context.Context, name string, q request) (response, error) {
	var a response
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	c, err := r.dial(ctx, name)
	if err != nil {
		return a, err
	}
	defer c.Close()
	end, _ := ctx.Deadline()
	_ = c.SetDeadline(end)
	if err := json.NewEncoder(c).Encode(q); err != nil {
		return a, err
	}
	raw, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return a, fmt.Errorf("the agent's terminal did not answer: %w", err)
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, err
	}
	if a.Err != "" {
		return a, errors.New(a.Err)
	}
	return a, nil
}

// Create starts argv in a terminal of its own, rooted at dir.
func (r Runtime) Create(ctx context.Context, name, dir string, env map[string]string, argv []string) error {
	p, err := r.path(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(r.Dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", r.Dir)
	}
	if alive, _ := r.Alive(ctx, name); alive {
		return fmt.Errorf("a terminal named %s is already running", name)
	}
	in, err := json.Marshal(spec{Name: name, Dir: dir, Env: env, Argv: argv})
	if err != nil {
		return err
	}
	cmd, line, err := r.launch(p, dir, in)
	if err != nil {
		return err
	}
	select {
	case s := <-line:
		if s != "ok" {
			if s == "" {
				s = "the terminal host ended at once"
			}
			return errors.New(s)
		}
		return nil
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return ctx.Err()
	case <-time.After(wait):
		_ = cmd.Process.Kill()
		return errors.New("the agent's terminal did not start in time")
	}
}

func (r Runtime) launch(socket, dir string, in []byte) (*exec.Cmd, <-chan string, error) {
	var last error
	for _, attr := range detached() {
		cmd := exec.Command(r.Exe, "pty-host", socket)
		cmd.SysProcAttr = attr
		cmd.Stdin = strings.NewReader(string(in))
		// A plain pipe, not cmd.StdoutPipe: Wait would close that one early.
		pr, pw, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		cmd.Stdout = pw
		err = cmd.Start()
		pw.Close()
		if err != nil {
			pr.Close()
			last = err
			continue
		}
		line := make(chan string, 1)
		go func() {
			s, _ := bufio.NewReader(pr).ReadString('\n')
			pr.Close()
			line <- strings.TrimSpace(s)
			_ = cmd.Wait()
		}()
		return cmd, line, nil
	}
	return nil, nil, last
}

// Alive probes a session. alive=false with err=nil means it is confirmed
// gone; an error means the probe itself failed.
func (r Runtime) Alive(ctx context.Context, name string) (bool, error) {
	_, err := r.ask(ctx, name, request{Op: "info"})
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, errGone):
		return false, nil
	}
	return false, err
}

// Send pastes text into the agent and submits it.
func (r Runtime) Send(ctx context.Context, name, text string) error {
	if _, err := r.ask(ctx, name, request{Op: "paste", Data: text}); err != nil {
		return err
	}
	settle := r.Settle
	if settle <= 0 {
		settle = 300 * time.Millisecond
	}
	return tmux.PressEnter(ctx, text, settle,
		func() error { _, err := r.ask(ctx, name, request{Op: "key", Data: "Enter"}); return err },
		func() (string, error) { return r.Screen(ctx, name) })
}

// WaitReady waits, up to d, until the agent's message box is on screen.
func (r Runtime) WaitReady(ctx context.Context, name string, d time.Duration) {
	tmux.WaitForBox(ctx, d, func() (string, error) { return r.Screen(ctx, name) })
}

// Keys presses one of the keys menus need.
func (r Runtime) Keys(ctx context.Context, name, key string) error {
	if !tmux.AllowedKey(key) {
		return fmt.Errorf("key %q is not allowed", key)
	}
	_, err := r.ask(ctx, name, request{Op: "key", Data: key})
	return err
}

// Capture is the screen with the last of its scrollback.
func (r Runtime) Capture(ctx context.Context, name string) (string, error) {
	a, err := r.ask(ctx, name, request{Op: "screen", History: 200})
	return a.Text, err
}

// Screen is what is visible now.
func (r Runtime) Screen(ctx context.Context, name string) (string, error) {
	a, err := r.ask(ctx, name, request{Op: "screen"})
	return a.Text, err
}

// StyledScreen is Screen with its colours.
func (r Runtime) StyledScreen(ctx context.Context, name string) (string, error) {
	a, err := r.ask(ctx, name, request{Op: "screen", Styled: true})
	return a.Text, err
}

// LastInput is when someone last typed in an attached terminal, or zero when
// none is attached.
func (r Runtime) LastInput(ctx context.Context, name string) (time.Time, error) {
	a, err := r.ask(ctx, name, request{Op: "info"})
	return a.LastInput, err
}

// Kill ends the agent and everything it started. One that is already gone is
// not an error.
func (r Runtime) Kill(ctx context.Context, name string) error {
	_, err := r.ask(ctx, name, request{Op: "kill"})
	if errors.Is(err, errGone) {
		return nil
	}
	if err != nil {
		return err
	}
	for i := 0; i < 100; i++ {
		if alive, err := r.Alive(ctx, name); err == nil && !alive {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("the agent's terminal did not close")
}

// AttachArgv is the command that opens a session in your own terminal.
func (r Runtime) AttachArgv(name string) []string {
	p, err := r.path(name)
	if err != nil {
		return nil
	}
	return []string{r.Exe, "pty-attach", p}
}

// PanePIDs maps each running session to its agent's process id.
func (r Runtime) PanePIDs(ctx context.Context) (map[string]int, error) {
	files, err := filepath.Glob(filepath.Join(r.Dir, "*.sock"))
	if err != nil {
		return nil, err
	}
	pids := map[string]int{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".sock")
		if a, err := r.ask(ctx, name, request{Op: "info"}); err == nil && a.PID > 0 {
			pids[name] = a.PID
		}
	}
	return pids, nil
}
