package session

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
)

// Menu is the menu the agent shows right now (nil: none), read from its
// screen: what a command like /model opens, for the app to show as a popup.
func (m Manager) Menu(ctx context.Context, ref string) (*domain.Asking, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return nil, err
	}
	if s.Terminated || m.Runtime == nil {
		return nil, nil
	}
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return nil, err
	}
	return openMenu(screen, s.IsCodex()), nil
}

// ErrNoMenu means the agent is not showing a question to answer: it was
// answered already (in the terminal, or by an earlier click), or it moved on.
var ErrNoMenu = errors.New("no question is open")

// OpenMenu is the menu an agent shows right now and waits on, read from its
// screen: a permission request or a choice. A numbered list in the agent's
// own reply is not one: a real menu replaces the message box (or carries
// Claude Code's "Enter to confirm · Esc to cancel" line).
func OpenMenu(screen string) *domain.Asking { return openMenu(screen, false) }

// openMenu with strict set needs the menu's key hints on screen: Codex draws
// its message box differently, so a missing Claude Code box proves nothing.
func openMenu(screen string, strict bool) *domain.Asking {
	if a := DetectChecklist(screen); a != nil {
		return a
	}
	a := DetectMenu(screen)
	screen = tmux.NumberMenu(screen)
	if a == nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(screen, "\r", ""), "\n"), "\n")
	last := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if optionLine.MatchString(strings.TrimSpace(strings.Trim(strings.TrimSpace(lines[i]), boxChars))) {
			last = i
			break
		}
	}
	if last < 0 {
		return nil
	}
	// A real menu marks its highlighted option (❯ 1. Yes). A numbered list
	// in the agent's text, such as an error's "1. Connect to the VPN", has
	// no such mark.
	cursor := false
	for _, l := range lines {
		if cursorOption.MatchString(strings.TrimSpace(strings.Trim(strings.TrimSpace(l), boxChars))) {
			cursor = true
			break
		}
	}
	if !cursor {
		return nil
	}
	// Below a real menu there is only its frame and key hints. A message
	// box under the options means they are part of the agent's reply.
	tail := lines[last+1:]
	for _, l := range tail {
		t := strings.TrimSpace(strings.Trim(strings.TrimSpace(l), boxChars))
		if composerLine.MatchString(t) || strings.Contains(t, "for shortcuts") {
			return nil
		}
	}
	if strict && !menuFooter.MatchString(strings.Join(tail, "\n")) {
		return nil
	}
	return a
}

// composerLine is Claude Code's message box prompt: "> " or "❯ " with what
// you are typing (never a numbered option).
var composerLine = regexp.MustCompile(`^(>|❯)([\s\x{00a0}]|$)`)

// cursorOption is a menu's highlighted option: the cursor, then its number.
var cursorOption = regexp.MustCompile(`^(❯|›|>)[\s\x{00a0}]*[1-9]\.\s`)

var (
	alwaysOption = regexp.MustCompile(`(?i)don['’]?t ask again|always|allow all|(for|during) (this|the (rest of the )?) ?session|auto-accept|from now on|remember`)
	yesOption    = regexp.MustCompile(`(?i)^(yes|allow|approve|proceed|continue|ok)\b`)
	noOption     = regexp.MustCompile(`(?i)^(no|deny|reject|decline|cancel)\b`)
)

// IsYesNo reports whether a menu is a permission request: a yes or a no.
func IsYesNo(a *domain.Asking) bool {
	yes, no := false, false
	for _, o := range a.Options {
		yes = yes || yesOption.MatchString(o)
		no = no || noOption.MatchString(o)
	}
	return yes && no
}

// MenuKey picks the key that gives choice on menu: an option's digit
// ("1".."9"), or allow, always or deny matched to the menu's own wording.
// deny falls back to Esc, which every Claude Code menu takes as "no".
func MenuKey(menu *domain.Asking, choice string) (string, string, error) {
	if menu == nil || len(menu.Options) == 0 {
		return "", "", ErrNoMenu
	}
	label := func(i int) string { return menu.Options[i] }
	if len(choice) == 1 && choice[0] >= '1' && choice[0] <= '9' {
		i := int(choice[0] - '1')
		if i >= len(menu.Options) {
			return "", "", fmt.Errorf("choose an option from 1 to %d", len(menu.Options))
		}
		return choice, label(i), nil
	}
	switch strings.ToLower(choice) {
	case "allow", "yes":
		for i, o := range menu.Options {
			if yesOption.MatchString(o) && !alwaysOption.MatchString(o) {
				return fmt.Sprint(i + 1), label(i), nil
			}
		}
		return "1", label(0), nil
	case "always":
		for i, o := range menu.Options {
			if alwaysOption.MatchString(o) && !noOption.MatchString(o) {
				return fmt.Sprint(i + 1), label(i), nil
			}
		}
		return "", "", errors.New("this question has no \"always\" option: choose Allow or Deny")
	case "deny", "no":
		for i, o := range menu.Options {
			if noOption.MatchString(o) {
				return fmt.Sprint(i + 1), label(i), nil
			}
		}
		return "Escape", "No (Esc)", nil
	}
	return "", "", fmt.Errorf("answer with allow, always, deny or an option's number, not %q", choice)
}

// Answer answers the menu an agent shows: it reads the screen first, so a
// click on a question that is already gone never ends up typed into the
// agent's message box, and the key matches this menu's own options.
func (m Manager) Answer(ctx context.Context, ref, choice string) (domain.Session, error) {
	return m.Reply(ctx, ref, Reply{Choice: choice})
}

// Reply answers a question: one option (Choice), your own words (Text, for
// the option that takes them), or the options to tick (Picks, 1-based).
type Reply struct {
	Choice string
	Text   string
	Picks  []int
}

// Reply is Answer for every kind of question.
func (m Manager) Reply(ctx context.Context, ref string, r Reply) (domain.Session, error) {
	choice := r.Choice
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	if s.Terminated || s.Activity == domain.ActivityExited || m.Runtime == nil {
		return s, fmt.Errorf("%s is no longer running", s.Name)
	}
	defer Typing(s.Runtime)()
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return s, err
	}
	menu := openMenu(screen, s.IsCodex())
	if menu == nil {
		// Nothing to answer: say so, and stop showing the buttons.
		m.settleMenu(ctx, s.ID, "")
		cur, _ := m.Store.Get(ctx, s.ID)
		return cur, fmt.Errorf("%w: %s is not asking anything right now (it may have been answered in its terminal)", ErrNoMenu, s.Name)
	}
	var key, label string
	switch text := strings.Join(strings.Fields(r.Text), " "); {
	case text != "":
		if menu.Write == 0 || menu.Multi {
			return s, fmt.Errorf("%s's question takes one of its options, not other words", s.Name)
		}
		if err := m.highlight(ctx, s, menu, menu.Write-1); err != nil {
			return s, err
		}
		if err := m.Runtime.Send(ctx, s.Runtime, text); err != nil {
			return s, err
		}
		label = "“" + clip(text, 200) + "”"
	case menu.Multi && choice != "deny":
		picks := r.Picks
		if n := len(choice); picks == nil && n == 1 && choice[0] >= '1' && choice[0] <= '9' {
			picks = []int{int(choice[0] - '0')} // the phone's buttons choose one
		}
		if picks == nil {
			return s, errors.New("tick the options you want, then submit")
		}
		if label, err = m.tick(ctx, s, menu, picks); err != nil {
			return s, err
		}
	default:
		if key, label, err = MenuKey(menu, choice); err != nil {
			return s, err
		}
		if menu.Write > 0 && key == fmt.Sprint(menu.Write) {
			return s, errors.New("write your own answer for that option")
		}
		if err := m.pressMenu(ctx, s, screen, menu, key); err != nil {
			return s, err
		}
	}
	// Check it took: the same question with the same options still on
	// screen means Claude Code did not accept the answer.
	time.Sleep(450 * time.Millisecond)
	var next *domain.Asking // the question that follows, if it is up already
	if after, err := m.Runtime.Screen(ctx, s.Runtime); err == nil {
		// The very same screen (a next request for another command differs).
		next = openMenu(after, s.IsCodex())
		if next != nil && sameMenu(next, menu) && after == screen {
			return s, fmt.Errorf("%s's terminal did not take the answer. Try again; if it still does not, use its Terminal tab and tell us what the question looks like", s.Name)
		}
	}
	m.Lifecycle.AddEvent(ctx, s.ID, "answer", "You", "Answered “"+menu.Question+"”: "+label)
	_, _ = m.Lifecycle.SetMenu(ctx, s.ID, next)
	// Look again shortly: another request may follow (several tools in a
	// row), or the agent is back at work.
	go func(id domain.SessionID, denied bool) {
		bg := context.WithoutCancel(ctx)
		for _, wait := range []time.Duration{500 * time.Millisecond, 1200 * time.Millisecond} {
			time.Sleep(wait)
			kind := ""
			if denied {
				kind = "denied"
			}
			if m.settleMenu(bg, id, kind) {
				return
			}
		}
	}(s.ID, key == "Escape" || noOption.MatchString(label))
	cur, err := m.Store.Get(ctx, s.ID)
	return cur, err
}

// pressMenu picks an option the way every Claude Code menu takes it: move the
// highlight with the arrow keys, then Enter. Typing the option's number is
// not safe: in newer Claude Code the highlighted "Yes" takes typed notes, so
// "1" would be added to it as text. Esc answers "no".
func (m Manager) pressMenu(ctx context.Context, s domain.Session, screen string, menu *domain.Asking, key string) error {
	if key == "Escape" {
		return m.Runtime.Keys(ctx, s.Runtime, "Escape")
	}
	want := int(key[0] - '1')
	cur := menuCursor(screen)
	if cur < 0 {
		cur = 0
	}
	// Notes typed into the highlighted option by earlier clicks ("Yes, 111")
	// are deleted first, so they are not sent along with the answer.
	if cur < len(menu.Options) {
		for i := typedNote(menu.Options[cur]); i > 0; i-- {
			if err := m.Runtime.Keys(ctx, s.Runtime, "BSpace"); err != nil {
				return err
			}
		}
	}
	step := "Down"
	if want < cur {
		step = "Up"
	}
	for n := abs(want - cur); n > 0; n-- {
		if err := m.Runtime.Keys(ctx, s.Runtime, step); err != nil {
			return err
		}
	}
	return m.Runtime.Keys(ctx, s.Runtime, "Enter")
}

// readMenu is the menu on the agent's screen, which must still be asking q.
func (m Manager) readMenu(ctx context.Context, s domain.Session, q string) (*domain.Asking, error) {
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return nil, err
	}
	a := openMenu(screen, s.IsCodex())
	if a == nil || a.Question != q || a.Cursor == 0 {
		return nil, fmt.Errorf("%s's question changed while it was being answered; look at it again", s.Name)
	}
	return a, nil
}

// highlight moves the menu's cursor to option i (0-based) and checks that it
// is there.
func (m Manager) highlight(ctx context.Context, s domain.Session, menu *domain.Asking, i int) error {
	for try := 0; try < 4; try++ {
		cur, err := m.readMenu(ctx, s, menu.Question)
		if err != nil {
			return err
		}
		at := cur.Cursor - 1
		if at == i {
			return nil
		}
		step := "Down"
		if i < at {
			step = "Up"
		}
		for n := abs(i - at); n > 0; n-- {
			if err := m.Runtime.Keys(ctx, s.Runtime, step); err != nil {
				return err
			}
		}
		time.Sleep(menuPause)
	}
	return fmt.Errorf("%s's terminal did not move to that option", s.Name)
}

// menuPause gives Claude Code time to redraw a menu after a key.
const menuPause = 180 * time.Millisecond

// tick sets a question's tick boxes to exactly picks and submits it. It
// reads the screen after every step, so nothing is submitted unless the
// boxes show what was asked for.
func (m Manager) tick(ctx context.Context, s domain.Session, menu *domain.Asking, picks []int) (string, error) {
	want := make([]bool, len(menu.Options))
	var names []string
	for _, p := range picks {
		if p < 1 || p > len(want) {
			return "", fmt.Errorf("choose options from 1 to %d", len(want))
		}
		if p == menu.Write {
			return "", errors.New("that option takes your own words")
		}
		if !want[p-1] {
			want[p-1] = true
			names = append(names, menu.Options[p-1])
		}
	}
	for i := range want {
		if i+1 == menu.Write {
			continue
		}
		cur, err := m.readMenu(ctx, s, menu.Question)
		if err != nil {
			return "", err
		}
		if cur.Checked[i] == want[i] {
			continue
		}
		if err := m.highlight(ctx, s, menu, i); err != nil {
			return "", err
		}
		if err := m.Runtime.Keys(ctx, s.Runtime, "Space"); err != nil {
			return "", err
		}
		time.Sleep(menuPause)
		if cur, err = m.readMenu(ctx, s, menu.Question); err != nil {
			return "", err
		}
		if cur.Checked[i] != want[i] {
			return "", fmt.Errorf("%s's terminal did not tick “%s”; nothing was submitted", s.Name, menu.Options[i])
		}
	}
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return "", err
	}
	if !checklistFooter.MatchString(screen) {
		// A Submit button sits under the options: go down to it.
		if err := m.highlight(ctx, s, menu, len(want)-1); err != nil {
			return "", err
		}
		if err := m.Runtime.Keys(ctx, s.Runtime, "Down"); err != nil {
			return "", err
		}
		time.Sleep(menuPause)
		if screen, err = m.Runtime.Screen(ctx, s.Runtime); err != nil {
			return "", err
		}
		on := false
		for _, l := range strings.Split(screen, "\n") {
			l = strings.TrimSpace(strings.Trim(strings.TrimSpace(l), boxChars))
			on = on || (submitRow.MatchString(l) && strings.ContainsAny(l, "❯›>"))
		}
		if !on {
			return "", fmt.Errorf("%s's options are ticked, but Orbyte could not reach its Submit button", s.Name)
		}
	}
	if len(names) == 0 {
		names = []string{"none"}
	}
	return strings.Join(names, ", "), m.Runtime.Keys(ctx, s.Runtime, "Enter")
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// menuCursor is the index of the highlighted option (❯ 2. ...), or -1.
func menuCursor(screen string) int {
	lines := strings.Split(strings.ReplaceAll(tmux.NumberMenu(screen), "\r", ""), "\n")
	idx := -1
	for _, l := range lines {
		t := strings.TrimSpace(strings.Trim(strings.TrimSpace(l), boxChars))
		if m := optionLine.FindStringSubmatch(t); m != nil && cursorOption.MatchString(t) {
			idx = int(m[1][0] - '1')
		}
	}
	return idx
}

// typedNote counts digits an earlier click left in an option ("Yes, 111").
var typedNoteRE = regexp.MustCompile(`^(?i:yes|no)[^,]*,\s*([0-9]+)\s*$`)

func typedNote(option string) int {
	if m := typedNoteRE.FindStringSubmatch(strings.TrimSpace(option)); m != nil {
		return len(m[1])
	}
	return 0
}

func sameMenu(a, b *domain.Asking) bool {
	return a.Question == b.Question && strings.Join(a.Options, "\n") == strings.Join(b.Options, "\n")
}

// settleMenu reads the agent's screen and records what it shows: a new menu
// (it keeps waiting on you), or none (it went back to work, or after a "no"
// it waits for your next message). It reports whether it found a menu.
func (m Manager) settleMenu(ctx context.Context, id domain.SessionID, after string) bool {
	s, err := m.Store.Get(ctx, id)
	if err != nil || s.Terminated {
		return false
	}
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return false
	}
	if menu := openMenu(screen, s.IsCodex()); menu != nil {
		if s.Asking != nil {
			_, _ = m.Lifecycle.SetAsking(ctx, id, menu)
			return true
		}
		if !s.Activity.NeedsInput() {
			_, _ = m.Lifecycle.ApplyHook(ctx, id, domain.ActivityBlocked, menu.Question)
		}
		_, _ = m.Lifecycle.SetMenu(ctx, id, menu)
		return true
	}
	if s.Asking != nil {
		_, _ = m.Lifecycle.SetAsking(ctx, id, nil)
	}
	if s.Activity == domain.ActivityBlocked {
		// The question is gone. After a "no" Claude stops and waits for
		// you to say what to do instead; otherwise it is running the tool.
		next := domain.ActivityActive
		if after == "denied" {
			next = domain.ActivityIdle
		}
		_, _ = m.Lifecycle.ApplyHook(ctx, id, next, "")
	}
	_, _ = m.Lifecycle.SetMenu(ctx, id, nil)
	return false
}

// WatchMenu records the menu of an agent that waits on you, so the buttons
// you see are the ones on its screen. Called when a permission request
// arrives and on every check.
func (m Manager) WatchMenu(ctx context.Context, s domain.Session) {
	if s.Terminated || s.Asking != nil || s.Activity != domain.ActivityBlocked {
		if s.Menu != nil && !s.Activity.NeedsInput() {
			_, _ = m.Lifecycle.SetMenu(ctx, s.ID, nil)
		}
		return
	}
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return
	}
	_, _ = m.Lifecycle.SetMenu(ctx, s.ID, openMenu(screen, s.IsCodex()))
}

// menuInTheWay reports a menu that would swallow a typed message: Enter
// would pick its highlighted option instead of sending your words.
func (m Manager) menuInTheWay(ctx context.Context, s domain.Session) *domain.Asking {
	// Only an agent that is waiting on you can have a menu open: one that
	// finished its turn or is working is ready for a message.
	if m.Runtime == nil || (s.Asking == nil && !s.Activity.NeedsInput()) {
		return nil
	}
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return nil
	}
	return openMenu(screen, s.IsCodex())
}
