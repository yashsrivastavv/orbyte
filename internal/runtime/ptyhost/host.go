// Package ptyhost runs agents without tmux. Each agent gets a small process
// of its own, `orbyte pty-host`, that owns the agent's terminal (ConPTY on
// Windows) and keeps its screen (internal/runtime/vt). The host outlives the
// daemon, as a tmux session does: Orbyte can restart or update while agents
// work, and finds them again by name.
//
// The daemon talks to a host over a socket file in the data directory, which
// only you can open. A host that is gone has no working socket, and that is
// how Orbyte knows the agent ended.
package ptyhost

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/runtime/vt"
)

// The size agents see when no terminal is attached, the same as in tmux.
const (
	cols, rows = 220, 50
	scrollback = 2000
)

// spec is what a host is started with, on its standard input (so nothing in
// it shows up in a process list).
type spec struct {
	Name string            `json:"name"`
	Dir  string            `json:"dir"`
	Env  map[string]string `json:"env"`
	Argv []string          `json:"argv"`
}

// request is one line from the daemon; response is the answer.
type request struct {
	Op      string `json:"op"` // info, screen, paste, key, kill, attach
	History int    `json:"history,omitempty"`
	Styled  bool   `json:"styled,omitempty"`
	Data    string `json:"data,omitempty"`
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
}

type response struct {
	Err       string    `json:"err,omitempty"`
	Text      string    `json:"text,omitempty"`
	PID       int       `json:"pid,omitempty"`
	LastInput time.Time `json:"lastInput,omitzero"`
}

// terminal is a program running in a pseudo terminal.
type terminal interface {
	io.Reader // what the program writes; ends after it exits
	io.Writer // what is typed
	Resize(cols, rows int) error
	PID() int
	Wait()  // until the program exits
	Close() // ends the program and everything it started
}

type viewer struct {
	conn  net.Conn
	out   chan []byte
	input time.Time
}

type host struct {
	tty terminal

	mu      sync.Mutex
	screen  *vt.Term
	viewers map[*viewer]bool

	typed chan typing
	done  chan struct{}
	end   sync.Once
}

type typing struct {
	data []byte
	err  chan error
}

// Run is `orbyte pty-host <socket>`: it reads its spec from in, starts the
// program, says "ok" (or what went wrong) on out, and serves until the
// program ends.
func Run(socket string, in io.Reader, out io.Writer) error {
	fail := func(err error) error { fmt.Fprintln(out, strings.ReplaceAll(err.Error(), "\n", " ")); return err }
	var s spec
	if err := json.NewDecoder(in).Decode(&s); err != nil {
		return fail(err)
	}
	if len(s.Argv) == 0 {
		return fail(errors.New("empty command"))
	}
	for k, v := range s.Env {
		os.Setenv(k, v)
	}
	os.Unsetenv("TMUX")
	if runtime.GOOS != "windows" {
		os.Setenv("TERM", "xterm-256color")
	}
	os.Setenv("COLORTERM", "truecolor")
	argv, err := resolve(s.Argv)
	if err != nil {
		return fail(err)
	}
	_ = os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		return fail(err)
	}
	defer os.Remove(socket)
	defer l.Close()
	_ = os.Chmod(socket, 0o600)
	tty, err := start(argv, s.Dir, cols, rows)
	if err != nil {
		return fail(fmt.Errorf("could not start %s: %w", argv[0], err))
	}
	h := &host{tty: tty, screen: vt.New(cols, rows, scrollback), viewers: map[*viewer]bool{}, typed: make(chan typing, 64), done: make(chan struct{})}
	h.screen.Reply = func(b []byte) {
		// Never wait here: the program may not read until its output is taken.
		select {
		case h.typed <- typing{data: append([]byte(nil), b...)}:
		default:
		}
	}
	fmt.Fprintln(out, "ok")
	if c, ok := out.(io.Closer); ok {
		c.Close()
	}
	go h.typist()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go h.serve(c)
		}
	}()
	h.read()
	h.stop()
	return nil
}

// stop ends the program, then the host.
func (h *host) stop() {
	h.end.Do(func() {
		close(h.done)
		h.tty.Close()
	})
}

// read keeps the screen current until the program is gone.
func (h *host) read() {
	buf := make([]byte, 32<<10)
	for {
		n, err := h.tty.Read(buf)
		if n > 0 {
			h.mu.Lock()
			h.screen.Write(buf[:n])
			for v := range h.viewers {
				select {
				case v.out <- append([]byte(nil), buf[:n]...):
				default: // a stuck terminal must not hold up the agent
					delete(h.viewers, v)
					v.conn.Close()
				}
			}
			h.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// typist writes what is typed, one thing after the other.
func (h *host) typist() {
	for {
		select {
		case <-h.done:
			return
		case t := <-h.typed:
			_, err := h.tty.Write(t.data)
			if t.err != nil {
				t.err <- err
			}
		}
	}
}

func (h *host) typeIn(b []byte) error {
	t := typing{data: b, err: make(chan error, 1)}
	select {
	case h.typed <- t:
	case <-h.done:
		return errors.New("the agent has ended")
	}
	select {
	case err := <-t.err:
		return err
	case <-h.done:
		return errors.New("the agent has ended")
	case <-time.After(10 * time.Second):
		return errors.New("the agent is not reading what is typed")
	}
}

func (h *host) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	raw, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	var q request
	if json.Unmarshal(raw, &q) != nil {
		return
	}
	var a response
	switch q.Op {
	case "info":
		a.PID = h.tty.PID()
		h.mu.Lock()
		for v := range h.viewers {
			if v.input.After(a.LastInput) {
				a.LastInput = v.input
			}
		}
		h.mu.Unlock()
	case "screen":
		h.mu.Lock()
		a.Text = h.screen.Text(q.History, q.Styled)
		h.mu.Unlock()
	case "paste":
		err = h.typeIn(h.pasted(q.Data))
	case "key":
		var b []byte
		if b, err = h.key(q.Data); err == nil {
			err = h.typeIn(b)
		}
	case "attach":
		h.attach(c, r, q)
		return
	case "kill":
	default:
		err = fmt.Errorf("unknown request %q", q.Op)
	}
	if err != nil {
		a.Err = err.Error()
	}
	_ = json.NewEncoder(c).Encode(a)
	if q.Op == "kill" {
		h.stop()
	}
}

// pasted is text as a terminal pastes it: line ends as Enter, and marked as
// one paste when the program asked for that, so they do not submit it.
func (h *host) pasted(text string) []byte {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r")
	text = strings.ReplaceAll(text, "\x1b", "") // cannot end the paste early
	h.mu.Lock()
	marked := h.screen.BracketedPaste
	h.mu.Unlock()
	if marked {
		text = "\x1b[200~" + text + "\x1b[201~"
	}
	return []byte(text)
}

func (h *host) key(name string) ([]byte, error) {
	h.mu.Lock()
	app := h.screen.AppCursor
	h.mu.Unlock()
	arrow := func(c string) []byte {
		if app {
			return []byte("\x1bO" + c)
		}
		return []byte("\x1b[" + c)
	}
	switch name {
	case "Escape":
		return []byte("\x1b"), nil
	case "Enter":
		return []byte("\r"), nil
	case "Tab":
		return []byte("\t"), nil
	case "BTab":
		return []byte("\x1b[Z"), nil
	case "BSpace":
		return []byte("\x7f"), nil
	case "Space":
		return []byte(" "), nil
	case "Up":
		return arrow("A"), nil
	case "Down":
		return arrow("B"), nil
	case "Right":
		return arrow("C"), nil
	case "Left":
		return arrow("D"), nil
	}
	if len(name) == 1 {
		return []byte(name), nil
	}
	return nil, fmt.Errorf("key %q is not known", name)
}

// What a viewer sends: a kind, a length and that many bytes.
const (
	frameInput  = 0
	frameResize = 1
)

func writeFrame(w io.Writer, kind byte, data []byte) error {
	b := make([]byte, 5, 5+len(data))
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], uint32(len(data)))
	_, err := w.Write(append(b, data...))
	return err
}

// attach connects someone's terminal to the agent's until it goes away.
func (h *host) attach(c net.Conn, r io.Reader, q request) {
	v := &viewer{conn: c, out: make(chan []byte, 1024), input: time.Now()}
	h.resize(q.Cols, q.Rows)
	h.mu.Lock()
	v.out <- h.screen.Redraw()
	h.viewers[v] = true
	h.mu.Unlock()
	gone := make(chan struct{})
	go func() {
		for {
			select {
			case b := <-v.out:
				if _, err := c.Write(b); err != nil {
					c.Close()
					return
				}
			case <-gone:
				return
			}
		}
	}()
	defer func() {
		close(gone)
		h.mu.Lock()
		delete(h.viewers, v)
		left := len(h.viewers)
		h.mu.Unlock()
		if left == 0 {
			h.resize(cols, rows)
		}
	}()
	head := make([]byte, 5)
	for {
		if _, err := io.ReadFull(r, head); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(head[1:])
		if n > 1<<20 {
			return
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err != nil {
			return
		}
		switch head[0] {
		case frameInput:
			h.mu.Lock()
			v.input = time.Now()
			h.mu.Unlock()
			if h.typeIn(data) != nil {
				return
			}
		case frameResize:
			if n == 4 {
				h.resize(int(binary.BigEndian.Uint16(data)), int(binary.BigEndian.Uint16(data[2:])))
			}
		}
	}
}

func (h *host) resize(w, hh int) {
	if w < 20 || hh < 5 || w > 1000 || hh > 500 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if ow, oh := h.screen.Size(); ow == w && oh == hh {
		return
	}
	h.screen.Resize(w, hh)
	_ = h.tty.Resize(w, hh)
}

// socketPath is where the host named name listens.
func socketPath(dir, name string) string { return filepath.Join(dir, name+".sock") }
