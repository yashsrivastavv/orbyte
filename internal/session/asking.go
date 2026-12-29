package session

import (
	"context"
	"regexp"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
)

// A numbered menu option as Claude Code draws it: "❯ 1. Yes, proceed".
var optionLine = regexp.MustCompile(`^(?:❯|›|>)?\s*([1-9])\.\s+(.+?)\s*$`)

// menuFooter is the hint Claude Code prints under its select menus.
var menuFooter = regexp.MustCompile(`(?i)enter to (confirm|select|continue)|esc to (cancel|exit|go back)|↑/↓`)

// boxChars frame Claude Code's dialogs.
const boxChars = "│┃╭╮╰╯─━┌┐└┘├┤┬┴┼║═"

// DetectMenu finds a numbered Claude Code menu on screen (the last one, at
// the bottom) and the question above it: what a person would answer by
// pressing a digit. It returns nil when there is none.
func DetectMenu(screen string) *domain.Asking {
	plain := screen
	screen = tmux.NumberMenu(screen)
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	// The top of a dialog's frame: its title is never above it.
	top := make([]bool, len(lines))
	for i, l := range lines {
		t := strings.TrimSpace(l)
		top[i] = strings.HasPrefix(t, "╭") || strings.HasPrefix(t, "┌")
	}
	for i := range lines {
		lines[i] = strings.TrimSpace(strings.Trim(strings.TrimSpace(lines[i]), boxChars))
	}
	// Walk up from the bottom to the last option, then up through options
	// n, n-1 ... 1 (wrapped option text may sit between them).
	end := -1
	for i := len(lines) - 1; i >= 0 && end < 0; i-- {
		if optionLine.MatchString(lines[i]) {
			end = i
		}
	}
	if end < 0 {
		return nil
	}
	var opts []string
	cursor := 0
	start, gap := end, 0
	for i := end; i >= 0; i-- {
		m := optionLine.FindStringSubmatch(lines[i])
		if m == nil {
			if gap++; gap > 3 {
				return nil
			}
			continue
		}
		opts = append([]string{m[2]}, opts...)
		if strings.HasPrefix(lines[i], "❯") || strings.HasPrefix(lines[i], "›") || strings.HasPrefix(lines[i], ">") {
			cursor = int(m[1][0] - '0')
		}
		start, gap = i, 0
		if m[1] == "1" {
			break
		}
	}
	// They must read 1, 2, 3... with at least two choices.
	if len(opts) < 2 {
		return nil
	}
	for n, i := 1, start; i <= end; i++ {
		if m := optionLine.FindStringSubmatch(lines[i]); m != nil {
			if m[1] != string(rune('0'+n)) {
				return nil
			}
			n++
		}
	}
	footer := false
	for i := end + 1; i < len(lines) && i <= end+6; i++ {
		if menuFooter.MatchString(lines[i]) {
			footer = true
		}
	}
	// The question: the nearest line above that asks one, cut after the
	// "?"; failing that, the paragraph right above the options.
	q := ""
	for i := start - 1; i >= 0 && start-i <= 16; i-- {
		if top[i] {
			break
		}
		if k := strings.Index(lines[i], "?"); k >= 0 {
			q = lines[i][:k+1]
			break
		}
	}
	if q == "" {
		// The dialog's first line: the top of the text right above the
		// options, up to two blank lines or ten lines up.
		blank := 0
		for i := start - 1; i >= 0 && start-i <= 10; i-- {
			if top[i] {
				break
			}
			if lines[i] == "" {
				if blank++; blank >= 2 && q != "" {
					break
				}
				continue
			}
			blank = 0
			q = lines[i]
		}
	}
	if !footer && !strings.HasSuffix(q, "?") {
		return nil
	}
	if q == "" {
		q = "Choose an option"
	}
	if r := []rune(q); len(r) > 200 {
		q = string(r[:200]) + "…"
	}
	a := &domain.Asking{Question: q, Options: opts, Cursor: cursor, Notes: optionNotes(lines, start, end), Body: questionBody(screen, start, q)}
	if a.Body == "" && plain != screen {
		// This kind says what it is about under its question: the folder.
		a.Body = underQuestion(lines[:start], a.Question)
	}
	finishAsking(a)
	return a
}

func underQuestion(lines []string, question string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], question) {
			return strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
		}
	}
	return ""
}

// optionNotes is the text under each option: its description, or the rest
// of a long one. Nil when no option has any.
func optionNotes(lines []string, start, end int) []string {
	var notes []string
	any, last := false, end
	for i := start; i < len(lines) && i <= end+3; i++ {
		l := lines[i]
		if optionLine.MatchString(l) {
			notes = append(notes, "")
			last = i
			continue
		}
		if l == "" || menuFooter.MatchString(l) || submitRow.MatchString(l) || i > last+3 {
			if i > end {
				break
			}
			continue
		}
		n := len(notes) - 1
		notes[n] = strings.TrimSpace(notes[n] + " " + l)
		any = true
	}
	if !any {
		return nil
	}
	return notes
}

// headerRow is the tab line over Claude's questions ("← ☐ Database ✔ Submit →").
var headerRow = regexp.MustCompile(`^(←|→|☐|☒|☑|✔)`)

// questionBody is what stands between the dialog's top edge and its
// question. Without an edge on screen it is not certain where the dialog
// starts, so there is none.
func questionBody(screen string, optionRow int, question string) string {
	raw := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	clean := func(l string) string {
		return strings.TrimRight(strings.Trim(strings.TrimRight(l, " "), "│┃"), " ")
	}
	at := -1
	for i := optionRow - 1; i >= 0 && at < 0; i-- {
		if strings.Contains(raw[i], strings.TrimSuffix(question, "…")) {
			at = i
		}
	}
	if at < 0 {
		return ""
	}
	edge := -1
	for i := at - 1; i >= 0 && edge < 0; i-- {
		t := strings.TrimSpace(raw[i])
		if strings.HasPrefix(t, "╭") || strings.HasPrefix(t, "┌") || (tmux.IsRule(t) && strings.ContainsAny(t[:3], "─━▔")) {
			edge = i
		}
	}
	if edge < 0 {
		return ""
	}
	var out []string
	for _, l := range raw[edge+1 : at] {
		l = clean(l)
		if headerRow.MatchString(strings.TrimSpace(l)) || tmux.IsRule(l) {
			continue
		}
		out = append(out, l)
	}
	// Take off the indent all lines share.
	indent := -1
	for _, l := range out {
		if t := strings.TrimLeft(l, " "); t != "" && (indent < 0 || len(l)-len(t) < indent) {
			indent = len(l) - len(t)
		}
	}
	for i, l := range out {
		if indent > 0 && len(l) >= indent {
			out[i] = l[indent:]
		}
	}
	body := strings.Trim(strings.Join(out, "\n"), "\n")
	if r := []rune(body); len(r) > 6000 {
		body = string(r[:6000]) + "…"
	}
	return body
}

var (
	// A tick box in front of an option, as Claude Code and Codex draw it.
	tickBox = regexp.MustCompile(`^(\[[ xX✓✔]\]|[☐☑☒◻◼◯◉])\s+(.+)$`)
	// writeOption is the one that takes your own words.
	writeOption = regexp.MustCompile(`(?i)^type (something|here|your)`)
	// submitRow is the button under a list of tick boxes.
	submitRow = regexp.MustCompile(`(?i)^(❯|›|>)?\s*(submit|next|done)\s*$`)
	// checklistRow is a tick box option without a number.
	checklistRow    = regexp.MustCompile(`^(❯|›|>)?\s*((?:\[[ xX✓✔]\]|[☐☑☒◻◼◯◉])\s+.+?)\s*$`)
	checklistFooter = regexp.MustCompile(`(?i)space to (select|toggle)`)
)

func ticked(box string) bool { return strings.ContainsAny(box, "xX✓✔☑☒◼◉") }

// finishAsking reads tick boxes off the options and finds the one that
// takes your own words.
func finishAsking(a *domain.Asking) {
	checked := make([]bool, len(a.Options))
	for i, o := range a.Options {
		if m := tickBox.FindStringSubmatch(o); m != nil {
			a.Multi = true
			checked[i], a.Options[i] = ticked(m[1]), strings.TrimSpace(m[2])
		}
		if a.Write == 0 && writeOption.MatchString(a.Options[i]) {
			a.Write = i + 1
		}
	}
	if a.Multi {
		a.Checked = checked
	}
}

// DetectChecklist finds a list of tick boxes without numbers, such as the
// MCP servers a repository brings: Space ticks, Enter confirms.
func DetectChecklist(screen string) *domain.Asking {
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(screen, "\r", ""), "\n "), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(strings.Trim(strings.TrimSpace(lines[i]), boxChars))
	}
	a := &domain.Asking{}
	first, last := -1, -1
	for i := len(lines) - 1; i >= 0; i-- {
		m := checklistRow.FindStringSubmatch(lines[i])
		if m == nil {
			if first >= 0 && first-i > 2 {
				break
			}
			continue
		}
		if last < 0 {
			last = i
		}
		first = i
		a.Options = append([]string{m[2]}, a.Options...)
		if m[1] != "" {
			a.Cursor = len(a.Options) // counted from the end, turned round below
		}
	}
	if first < 0 || a.Cursor == 0 || !checklistFooter.MatchString(strings.Join(lines[last+1:], "\n")) || len(lines)-last > 8 {
		return nil
	}
	a.Cursor = len(a.Options) - a.Cursor + 1
	blank := 0
	for i := first - 1; i >= 0 && first-i <= 8 && blank < 2; i-- {
		if lines[i] == "" {
			blank++
			continue
		}
		a.Question = strings.TrimSpace(lines[i] + "\n" + a.Question)
	}
	a.Question = strings.ReplaceAll(a.Question, "\n", " ")
	if a.Question == "" {
		a.Question = "Choose one or more"
	}
	finishAsking(a)
	return a
}

// startupQuestion is a question Claude Code asks before it runs. It can come
// after the SessionStart hook, so the agent already looks idle.
var startupQuestion = regexp.MustCompile(`(?i)mcp server|\.mcp\.json|trust (the files|this|every)\b`)

func anyMenu(screen string) *domain.Asking {
	if a := DetectChecklist(screen); a != nil {
		return a
	}
	return DetectMenu(screen)
}

// watchStartup reads the terminal of an agent that may be at a question
// Claude Code asks before it runs, and records it, so the person sees it in
// Needs you instead of an agent that seems idle or stuck at "Starting".
func (m Manager) watchStartup(ctx context.Context, s domain.Session) {
	starting := s.Activity == domain.ActivityStarting || s.Asking != nil
	if !starting && s.Activity != domain.ActivityIdle {
		return
	}
	// Only the visible screen: an answered menu may linger in scrollback.
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return
	}
	if starting {
		_, _ = m.Lifecycle.SetAsking(ctx, s.ID, anyMenu(screen))
		return
	}
	// Idle: only a real menu with one of those questions, never a list in
	// the agent's reply or a menu you opened yourself.
	if a := openMenu(screen, true); a != nil && startupQuestion.MatchString(a.Question+"\n"+strings.Join(a.Options, "\n")) {
		_, _ = m.Lifecycle.SetAsking(ctx, s.ID, a)
	}
}
