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
	return &domain.Asking{Question: q, Options: opts, Cursor: cursor}
}

// startupQuestion is a question Claude Code asks before it runs. It can come
// after the SessionStart hook, so the agent already looks idle.
var startupQuestion = regexp.MustCompile(`(?i)mcp server|\.mcp\.json|trust (the files|this folder)`)

// mcpChecklist is that question when a repository brings several MCP
// servers: a checklist without numbers, answered in the terminal.
var mcpChecklist = regexp.MustCompile(`(?i)\d+ new MCP servers found`)

const mcpChecklistNote = "Claude Code asks which of this repository's MCP servers to use. Choose in its terminal."

func atChecklist(screen string) bool {
	_, box := tmux.Composer(screen)
	return !box && mcpChecklist.MatchString(screen) && menuFooter.MatchString(screen)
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
	if !s.IsCodex() && s.Asking == nil && atChecklist(screen) {
		_, _ = m.Lifecycle.ApplyHook(ctx, s.ID, domain.ActivityWaiting, mcpChecklistNote)
		return
	}
	if starting {
		_, _ = m.Lifecycle.SetAsking(ctx, s.ID, DetectMenu(screen))
		return
	}
	// Idle: only a real menu with one of those questions, never a list in
	// the agent's reply or a menu you opened yourself.
	if a := openMenu(screen, true); a != nil && startupQuestion.MatchString(a.Question+"\n"+strings.Join(a.Options, "\n")) {
		_, _ = m.Lifecycle.SetAsking(ctx, s.ID, a)
	}
}
