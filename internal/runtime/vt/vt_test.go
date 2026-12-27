package vt

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func screen(w, h int, in string) string {
	t := New(w, h, 100)
	t.Write([]byte(in))
	return trim(t.Text(0, false))
}

func trim(s string) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range ls {
		ls[i] = strings.TrimRight(ls[i], " ")
	}
	return strings.TrimRight(strings.Join(ls, "\n"), "\n")
}

// full leaves out empty lines: how many of them a cleared screen adds to the
// scrollback is where tmux has its own ideas.
func full(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' }), "\n")
}

func TestScreen(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"text", "ab\r\ncd", "ab\ncd"},
		{"wrap joins", "0123456789abc", "0123456789abc"},
		{"exact width then newline", "0123456789\r\nab", "0123456789\nab"},
		{"move and overwrite", "hello\x1b[1;1HJ", "Jello"},
		{"erase to end", "hello\x1b[1;3H\x1b[K", "he"},
		{"clear", "hello\x1b[2J\x1b[Hx", "x"},
		{"split across writes", "\x1b[1;4Hé", "   é"},
		{"insert and delete characters", "abcdef\x1b[1;2H\x1b[2P\x1b[1@", "a def"},
		{"alternate screen leaves the first alone", "one\x1b[?1049hTWO\x1b[?1049l", "one"},
		{"wide", "漢字\x1b[1;2Hx", " x字"},
		{"osc title", "\x1b]0;hi\x07ok\x1b]8;;https://x\x1b\\link", "oklink"},
		{"line drawing", "\x1b(0lqk\x1b(B", "┌─┐"},
		{"tab", "a\tb", "a       b"},
		{"combining", "e\u0301x", "e\u0301x"},
	} {
		if got := screen(10, 4, c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestStyledAndRedraw(t *testing.T) {
	in := "plain \x1b[2mdim\x1b[22m \x1b[38;5;240mgrey\x1b[0m\r\n\x1b[1;48;2;1;2;3mx\x1b[0m\x1b[?2004h"
	a := New(20, 4, 10)
	a.Write([]byte(in))
	s := a.Text(0, true)
	if !strings.Contains(s, "\x1b[0;2mdim") || !strings.Contains(s, "38;5;240mgrey") || !strings.Contains(s, "48;2;1;2;3mx") {
		t.Errorf("%q", s)
	}
	b := New(20, 4, 10)
	b.Write(a.Redraw())
	if b.Text(0, true) != s || !b.BracketedPaste || b.cur.x != a.cur.x || b.cur.y != a.cur.y {
		t.Errorf("redraw: %q\nwant %q", b.Text(0, true), s)
	}
}

func TestReplies(t *testing.T) {
	a := New(20, 4, 10)
	var got string
	a.Reply = func(b []byte) { got += string(b) }
	a.Write([]byte("ab\x1b[6n\x1b[c"))
	if got != "\x1b[1;3R\x1b[?1;2c" {
		t.Errorf("%q", got)
	}
}

func TestResizeKeepsText(t *testing.T) {
	a := New(10, 4, 10)
	a.Write([]byte("1\r\n2\r\n3\r\n4"))
	a.Resize(8, 2)
	a.Resize(12, 3)
	if got := trim(a.Text(10, false)); got != "1\n2\n3\n4" {
		t.Errorf("%q", got)
	}
	for i := 0; i < 2000; i++ { // nothing panics at any size
		a.Resize(1+rand.Intn(20), 1+rand.Intn(9))
		a.Write([]byte(random(rand.New(rand.NewSource(int64(i))), 20)))
	}
}

// random is a run of the things full-screen programs send.
// (Not tabs: tmux 3.6 keeps them in what it captures, older ones write spaces.
// Wide characters are tested on their own: drawing over half of one is where
// terminals differ.)
func random(r *rand.Rand, n int) string {
	var b strings.Builder
	words := []string{"hello", "x", "─────────", "❯ 1. Yes", "a longer piece of text that wraps", "é", "✓", "   "}
	for i := 0; i < n; i++ {
		switch r.Intn(26) {
		case 0:
			fmt.Fprintf(&b, "\x1b[%d;%dH", 1+r.Intn(12), 1+r.Intn(40))
		case 1:
			fmt.Fprintf(&b, "\x1b[%d%c", 1+r.Intn(4), "ABCDEFG"[r.Intn(7)])
		case 2:
			fmt.Fprintf(&b, "\x1b[%dK", r.Intn(3))
		case 3:
			fmt.Fprintf(&b, "\x1b[%dJ", r.Intn(2))
		case 4:
			// Inserting lines outside the scroll region differs: tmux does
			// it, xterm ignores it. Nothing does that.
			if k := "LMP@X"[r.Intn(5)]; k == 'L' || k == 'M' {
				fmt.Fprintf(&b, "\x1b[r\x1b[%d;1H\x1b[%d%c", 1+r.Intn(12), 1+r.Intn(3), k)
			} else {
				fmt.Fprintf(&b, "\x1b[%d%c", 1+r.Intn(3), k)
			}
		case 5:
			top := 1 + r.Intn(5)
			fmt.Fprintf(&b, "\x1b[%d;%dr", top, top+1+r.Intn(5))
		case 6:
			b.WriteString("\x1b[r")
		case 7:
			fmt.Fprintf(&b, "\x1b[%d%c", 1+r.Intn(2), "ST"[r.Intn(2)])
		case 8:
			b.WriteString([]string{"\x1b7", "\x1b8", "\x1bM", "\x1bD", "\x1bE"}[r.Intn(5)])
		case 9:
			fmt.Fprintf(&b, "\x1b[%dm", []int{0, 1, 2, 7, 31, 39, 44, 49}[r.Intn(8)])
		case 10, 11, 12, 13:
			b.WriteString("\r\n")
		case 14:
			b.WriteString([]string{"\r", "\n"}[r.Intn(2)])
		default:
			b.WriteString(words[r.Intn(len(words))])
		}
	}
	return b.String()
}

// The screen must come out as tmux draws it: the rest of Orbyte was written
// against tmux's.
func TestSameAsTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("needs tmux")
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "s")
	run := func(args ...string) string {
		cmd := exec.Command("tmux", append([]string{"-S", sock, "-f", "/dev/null"}, args...)...)
		cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8", "TMUX=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v %s", args, err, out)
		}
		return string(out)
	}
	defer exec.Command("tmux", "-S", sock, "kill-server").Run()
	bad := 0
	for seed := 0; seed < 150 && bad < 5; seed++ {
		in := random(rand.New(rand.NewSource(int64(seed))), 60)
		file := filepath.Join(dir, "in")
		done := filepath.Join(dir, fmt.Sprint("done", seed))
		os.WriteFile(file, []byte(in), 0o600)
		run("-u", "new-session", "-d", "-s", "a", "-x", "40", "-y", "12", "stty raw -echo; cat "+file+"; touch "+done+"; sleep 100")
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(done); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(60 * time.Millisecond)
		want, wantAll := trim(run("capture-pane", "-p", "-t", "a")), trim(run("capture-pane", "-p", "-S", "-200", "-t", "a"))
		run("kill-session", "-t", "a")
		a := New(40, 12, 1000)
		a.Write([]byte(in))
		if got := trim(a.text(0, false, false)); got != want {
			bad++
			t.Errorf("seed %d: %q\n--- got\n%s\n--- tmux\n%s", seed, in, got, want)
		} else if got := trim(a.text(200, false, false)); full(got) != full(wantAll) {
			bad++
			t.Errorf("seed %d scrollback: %q\n--- got\n%s\n--- tmux\n%s", seed, in, got, wantAll)
		}
	}
}
