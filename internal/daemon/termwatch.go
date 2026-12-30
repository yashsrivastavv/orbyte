package daemon

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
)

// Terminal agents (Antigravity, Gemini CLI, OpenCode, Copilot, Grok) report
// nothing through hooks, so Orbyte reads their screen: a screen that keeps
// changing (a spinner, streaming output) is an agent at work, one that has
// been still for a while is an agent done with its turn. Their first message
// is typed in once the CLI has drawn itself and gone still.
const (
	termEvery   = 2 * time.Second
	termReady   = 3 * time.Second // still this long after starting: ready for its first message
	termWorking = 3 * time.Second // changed this recently: working
	termDone    = 8 * time.Second // still this long while working: its turn is over
)

type termSeen struct {
	screen    string
	changedAt time.Time
}

type termWatch struct {
	mu   sync.Mutex
	seen map[domain.SessionID]*termSeen
}

func (s *Server) termLoop(ctx context.Context) {
	t := time.NewTicker(termEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.WatchTerminals(ctx, time.Now())
		}
	}
}

// WatchTerminals looks at every running terminal agent once.
func (s *Server) WatchTerminals(ctx context.Context, now time.Time) {
	all, err := s.Sessions.Store.List(ctx)
	if err != nil {
		return
	}
	for _, x := range all {
		if !x.ViaTerminal() || x.Terminated || x.Archived || x.Runtime == "" {
			continue
		}
		screen, err := s.Sessions.Runtime.Screen(ctx, x.Runtime)
		if err != nil {
			continue
		}
		s.termLook(ctx, x, normalScreen(screen), now)
	}
}

func (s *Server) termLook(ctx context.Context, x domain.Session, screen string, now time.Time) {
	s.terms.mu.Lock()
	if s.terms.seen == nil {
		s.terms.seen = map[domain.SessionID]*termSeen{}
	}
	w := s.terms.seen[x.ID]
	if w == nil {
		w = &termSeen{screen: screen, changedAt: now}
		s.terms.seen[x.ID] = w
	}
	if screen != w.screen {
		w.screen, w.changedAt = screen, now
	}
	still := now.Sub(w.changedAt)
	s.terms.mu.Unlock()

	if tmux.MenuOnScreen(screen) {
		// A question (trust this folder, allow a command): it needs you,
		// read and answered the way Claude Code's menus are.
		s.Sessions.WatchMenu(ctx, x)
		return
	}
	lc := s.Sessions.Lifecycle
	if x.FirstMessage != "" {
		if strings.TrimSpace(screen) == "" || still < termReady {
			return // still starting
		}
		done := session.Typing(x.Runtime)
		err := s.Sessions.Runtime.Send(ctx, x.Runtime, x.FirstMessage)
		done()
		if err != nil {
			s.Log.Warn("terminal agent: first message", "agent", x.Name, "err", err)
			return
		}
		_, _ = s.Sessions.Store.Update(ctx, x.ID, func(cur *domain.Session) error {
			cur.FirstMessage = ""
			return nil
		})
		_, _ = lc.ApplyHook(ctx, x.ID, domain.ActivityActive, "")
		return
	}
	switch {
	case still < termWorking && x.Activity != domain.ActivityActive:
		_, _ = lc.ApplyHook(ctx, x.ID, domain.ActivityActive, "")
	case still >= termDone && (x.Activity == domain.ActivityActive || x.Activity == domain.ActivityStarting || x.Activity.NeedsInput()):
		_, _ = lc.ApplyHook(ctx, x.ID, domain.ActivityIdle, "")
	}
}

// normalScreen drops trailing spaces, so a redraw that changes nothing
// visible does not count as activity.
func normalScreen(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r", ""), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}
