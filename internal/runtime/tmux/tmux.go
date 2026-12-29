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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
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

// tmuxWait bounds one tmux command: a tmux that stops answering must not
// hold a request (and the app panel waiting on it) open for ever.
const tmuxWait = 15 * time.Second

func (r Runtime) run(ctx context.Context, args ...string) (string, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, tmuxWait)
		defer cancel()
	}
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
	return PressEnter(ctx, text, r.settle(),
		func() error { _, err := r.run(ctx, "send-keys", "-t", target, "Enter"); return err },
		func() (string, error) { return r.Screen(ctx, name) })
}

// PressEnter submits text that was just pasted, and presses Enter again
// while the agent's box still holds it. Any terminal can use it: enter
// presses the key, screenNow reads the visible screen.
func PressEnter(ctx context.Context, text string, settle time.Duration, enter func() error, screenNow func() (string, error)) error {
	for attempt := 0; attempt < 3; attempt++ {
		if err := sleep(ctx, settle); err != nil {
			return err
		}
		if err := enter(); err != nil {
			return err
		}
		if err := sleep(ctx, settle+200*time.Millisecond); err != nil {
			return err
		}
		// Only the visible screen: scrollback can still hold an older frame
		// with the text in the box. And never press Enter again once a menu
		// is up: it would pick the highlighted option for the user.
		screen, err := screenNow()
		if err != nil || MenuOnScreen(screen) || !StillInComposer(screen, text) {
			return nil
		}
	}
	return ErrNotTaken
}

// ErrNotTaken means the message was typed but is still in the agent's box:
// Enter did not send it.
var ErrNotTaken = errors.New("the message is still in the agent's box: it did not take it")

// WaitReady waits, up to d, until the agent's message box is on screen, so
// a message typed while it is still starting is not lost.
func (r Runtime) WaitReady(ctx context.Context, name string, d time.Duration) {
	WaitForBox(ctx, d, func() (string, error) { return r.Screen(ctx, name) })
}

// WaitForBox is WaitReady for any terminal.
func WaitForBox(ctx context.Context, d time.Duration, screenNow func() (string, error)) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if screen, err := screenNow(); err == nil {
			if _, ok := Composer(screen); ok {
				return
			}
		}
		if sleep(ctx, 300*time.Millisecond) != nil {
			return
		}
	}
}

// Keys presses one of a small set of keys, used to answer Claude Code's
// permission and choice menus from the UI.
func (r Runtime) Keys(ctx context.Context, name, key string) error {
	if !AllowedKey(key) {
		return fmt.Errorf("key %q is not allowed", key)
	}
	_, err := r.run(ctx, "send-keys", "-t", "="+name+":", key)
	return err
}

// AllowedKey reports whether Orbyte may press key: only what menus need.
func AllowedKey(key string) bool {
	allowed := map[string]bool{"Escape": true, "Enter": true, "Up": true, "Down": true, "Left": true, "Right": true, "Tab": true, "BTab": true, "BSpace": true, "Space": true, "s": true}
	for d := '1'; d <= '9'; d++ {
		allowed[string(d)] = true
	}
	return allowed[key]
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

var menuCursor = regexp.MustCompile(`(?m)^[\s│|]*(❯|›|>)[\s\x{00a0}]*[1-9]\.\s`)

// MenuOnScreen reports whether a numbered menu with a highlighted option is
// showing, such as a permission dialog or a question.
func MenuOnScreen(screen string) bool { return menuCursor.MatchString(NumberMenu(screen)) }

var (
	listFooter = regexp.MustCompile(`(?i)enter to (confirm|select|continue)`)
	listCursor = regexp.MustCompile(`^(\s*)(❯|›|>)([\s\x{00a0}]+)(\S.*)$`)
	numbered   = regexp.MustCompile(`^([1-9]\.\s|\[[ xX✓✔]\]|[☐☑☒◻◼◯◉])`)
	yesOrNo    = regexp.MustCompile(`(?i)^(yes|no)\b`)
)

// NumberMenu writes the numbers into a menu that Claude Code draws without
// them, so it is read like every other menu. Since 2.1.353 "Trust this
// repository?" is one, with "No, exit" highlighted:
//
//	> No, exit
//	  Yes, I trust this repository
//
//	enter to confirm · esc to cancel
//
// Only a list with a yes or a no in it counts: other lists, such as
// /resume's, are not questions to answer with a button. Any other screen
// comes back as it was.
func NumberMenu(screen string) string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	foot, below := -1, 0
	for i := len(lines) - 1; i >= 0 && below < 4; i-- {
		if listFooter.MatchString(lines[i]) {
			foot = i
			break
		}
		if strings.TrimSpace(lines[i]) != "" {
			below++
		}
	}
	if foot < 0 {
		return screen
	}
	// A frame's sides are not part of the options.
	bare := func(i int) string {
		return strings.TrimRight(strings.NewReplacer("│", " ", "┃", " ").Replace(lines[i]), " ")
	}
	end := foot - 1
	for end >= 0 && strings.TrimSpace(bare(end)) == "" {
		end--
	}
	start := end
	for start > 0 && strings.TrimSpace(bare(start-1)) != "" {
		start--
	}
	if end < 0 {
		return screen
	}
	col, cursor := -1, -1
	for i := start; i <= end; i++ {
		if m := listCursor.FindStringSubmatch(bare(i)); m != nil {
			if cursor >= 0 {
				return screen
			}
			cursor, col = i, utf8.RuneCountInString(m[1]+m[2]+m[3])
		}
	}
	if cursor < 0 {
		return screen
	}
	out := append([]string(nil), lines...)
	n, answer := 0, false
	for i := start; i <= end; i++ {
		r := []rune(bare(i))
		mark := "  "
		if i == cursor {
			mark = "❯ "
		} else if len(r) <= col || strings.TrimSpace(string(r[:col])) != "" {
			return screen // text that is not in the list's column
		}
		text := string(r[col:])
		if strings.HasPrefix(text, " ") {
			continue // the rest of a long option
		}
		if n++; n > 9 || numbered.MatchString(text) {
			return screen
		}
		answer = answer || yesOrNo.MatchString(text)
		out[i] = mark + strconv.Itoa(n) + ". " + text
	}
	if n < 2 || !answer {
		return screen
	}
	return strings.Join(out, "\n")
}

// ClearComposer empties the message box on a captured screen: for a grey
// suggestion of Claude Code's, which reads like something you typed once its
// colour is gone.
func ClearComposer(screen string) string {
	lines := strings.Split(screen, "\n")
	var rules []int
	for i, l := range lines {
		if IsRule(l) {
			rules = append(rules, i)
		}
	}
	if len(rules) < 2 {
		return screen
	}
	a, b := rules[len(rules)-2], rules[len(rules)-1]
	// A dialog has rules around it too: only the box starts with its prompt.
	if first := strings.TrimSpace(strings.Join(lines[a+1:b], "\n")); MenuOnScreen(screen) || !strings.HasPrefix(first, "❯") && !strings.HasPrefix(first, ">") {
		return screen
	}
	out := append(append([]string(nil), lines[:a+1]...), "❯ ")
	return strings.Join(append(out, lines[b:]...), "\n")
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

// StyledScreen is the visible pane with its colours (escape sequences), to
// tell text you typed from Claude Code's greyed-out suggestions.
func (r Runtime) StyledScreen(ctx context.Context, name string) (string, error) {
	return r.run(ctx, "capture-pane", "-p", "-e", "-J", "-t", "="+name+":")
}

// LastInput is when someone last pressed a key in a terminal attached to the
// session (Take over), or zero if no terminal is attached. Orbyte never types
// letters into the box itself, so text there with no recent key press is
// Claude Code's own suggestion, whatever colour it is drawn in.
func (r Runtime) LastInput(ctx context.Context, name string) (time.Time, error) {
	out, err := r.run(ctx, "list-clients", "-t", "="+name, "-F", "#{client_activity}")
	if err != nil {
		return time.Time{}, err
	}
	var last time.Time
	for _, f := range strings.Fields(out) {
		if n, err := strconv.ParseInt(f, 10, 64); err == nil && n > 0 {
			if t := time.Unix(n, 0); t.After(last) {
				last = t
			}
		}
	}
	return last, nil
}

// SuggestedDraft reports whether the text in Claude Code's message box is a
// suggestion it shows in grey (Tab accepts it) rather than text someone typed.
// styled is a StyledScreen capture.
func SuggestedDraft(styled string) bool {
	lines := strings.Split(strings.TrimRight(styled, "\n"), "\n")
	var rules []int
	for i, l := range lines {
		if IsRule(stripANSI(l)) {
			rules = append(rules, i)
		}
	}
	if len(rules) < 2 {
		return false
	}
	faint, plain := 0, 0
	for _, l := range lines[rules[len(rules)-2]+1 : rules[len(rules)-1]] {
		f, p := styleCount(l)
		faint, plain = faint+f, plain+p
	}
	return faint > 0 && faint >= plain*2
}

var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func stripANSI(s string) string { return ansiSeq.ReplaceAllString(s, "") }

// styleCount counts the letters drawn dim or grey and the ones drawn plain,
// leaving out the prompt marker and box edges.
func styleCount(line string) (faint, plain int) {
	dim, grey := false, false
	rest := line
	for len(rest) > 0 {
		if loc := ansiSeq.FindStringIndex(rest); loc != nil && loc[0] == 0 {
			seq := rest[:loc[1]]
			rest = rest[loc[1]:]
			if !strings.HasSuffix(seq, "m") {
				continue
			}
			params := strings.Split(strings.TrimSuffix(strings.TrimPrefix(seq, "\x1b["), "m"), ";")
			for i := 0; i < len(params); i++ {
				switch p := params[i]; {
				case p == "" || p == "0":
					dim, grey = false, false
				case p == "2":
					dim = true
				case p == "22":
					dim = false
				case p == "90" || p == "37":
					grey = true
				case p == "39":
					grey = false
				case p == "38" && i+2 < len(params) && params[i+1] == "5":
					n, _ := strconv.Atoi(params[i+2])
					grey = n == 8 || (n >= 240 && n <= 250)
					i += 2
				case p == "38" && i+4 < len(params) && params[i+1] == "2":
					r, _ := strconv.Atoi(params[i+2])
					g, _ := strconv.Atoi(params[i+3])
					b, _ := strconv.Atoi(params[i+4])
					grey = r == g && g == b && r > 70 && r < 170
					i += 4
				case (p >= "30" && p <= "36" && len(p) == 2) || p == "97":
					grey = false
				}
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(rest)
		rest = rest[size:]
		if unicode.IsSpace(r) || strings.ContainsRune("❯>│┃╭╮╰╯─", r) {
			continue
		}
		if dim || grey {
			faint++
		} else {
			plain++
		}
	}
	return faint, plain
}

// PanePIDs maps each session on this server to the process id of its pane:
// the agent's own process, under which everything it runs is started.
func (r Runtime) PanePIDs(ctx context.Context) (map[string]int, error) {
	out, err := r.run(ctx, "list-panes", "-a", "-F", "#{pane_pid} #{session_name}")
	if err != nil {
		return nil, err
	}
	pids := map[string]int{}
	for _, l := range strings.Split(out, "\n") {
		pid, name, ok := strings.Cut(strings.TrimSpace(l), " ")
		if n, err := strconv.Atoi(pid); ok && err == nil {
			pids[name] = n
		}
	}
	return pids, nil
}
