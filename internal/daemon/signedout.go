package daemon

import (
	"context"
	"regexp"
	"strings"
	"sync"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// Claude Code and Codex print these when their sign-in has expired or was
// revoked. No hook fires for a turn that failed that way, so without looking
// at the screen the agent would show as busy for ever.
var signedOutRE = regexp.MustCompile(`(?i)please run /login|run /login to|oauth token (has )?expired|invalid api key|not logged in|authentication_error|api error: 401|your session has expired|please log in again|codex login`)

// SignedOutNote is the attention a signed-out agent carries.
func signedOutNote(x domain.Session) string {
	if x.IsCodex() {
		return "Codex is signed out. Sign in again (codex login) in its terminal, then tell it to carry on."
	}
	return "Claude Code is signed out. Sign in again (/login): one sign-in covers every Claude Code agent on this computer. Then tell it to carry on."
}

// IsSignedOutNote reports whether an attention is the signed-out one.
func IsSignedOutNote(a string) bool {
	return strings.HasSuffix(a, "tell it to carry on.") && strings.Contains(a, "signed out")
}

type signedOut struct {
	mu   sync.Mutex
	seen map[domain.SessionID]string // the error line already flagged
}

// checkSignedOut looks at the bottom of each running agent's screen for a
// sign-in error, and makes that agent need you (once per error, so signing
// in and carrying on clears it even while the old line is still on screen).
func (s *Server) checkSignedOut(ctx context.Context, all []domain.Session) {
	for _, x := range all {
		if x.Terminated || x.Archived || x.Runtime == "" || x.ViaTerminal() || x.Activity == domain.ActivityExited || x.Activity == domain.ActivityStarting {
			continue
		}
		screen, err := s.Sessions.Runtime.Screen(ctx, x.Runtime)
		if err != nil {
			continue
		}
		line := signedOutLine(screen)
		s.signed.mu.Lock()
		if s.signed.seen == nil {
			s.signed.seen = map[domain.SessionID]string{}
		}
		was := s.signed.seen[x.ID]
		s.signed.seen[x.ID] = line
		s.signed.mu.Unlock()
		if line == "" || line == was || IsSignedOutNote(x.Attention) {
			continue
		}
		s.Log.Warn("agent signed out", "agent", x.Name, "line", line)
		if _, err := s.Sessions.Lifecycle.ApplyHook(ctx, x.ID, domain.ActivityWaiting, signedOutNote(x)); err == nil {
			_, _ = s.Sessions.Store.Update(ctx, x.ID, func(cur *domain.Session) error {
				cur.AddEvent("warning", "Orbyte", strings.TrimSuffix(signedOutNote(x), " Then tell it to carry on."))
				return nil
			})
		}
	}
}

// signedOutLine is the sign-in error on the bottom of the screen, if any.
func signedOutLine(screen string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n "), "\n")
	if len(lines) > 14 {
		lines = lines[len(lines)-14:]
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if signedOutRE.MatchString(lines[i]) {
			return strings.TrimSpace(lines[i])
		}
	}
	return ""
}
