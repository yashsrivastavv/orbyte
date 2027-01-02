package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/limits"
	"github.com/yashsrivastavv/orbyte/internal/session"
)

const (
	// resumeMargin is how long after a limit resets Orbyte carries an agent
	// on. Claude Code mostly does so itself; then Orbyte only steps in when it
	// has not after selfMargin.
	resumeMargin = 20 * time.Second
	selfMargin   = 3 * time.Minute
	// guessWait is how long to wait when a limit does not say when it resets.
	guessWait = 30 * time.Minute
	// maxCarried is how often in a row an agent is carried on without it
	// finishing a turn in between.
	maxCarried = 4
	// resumeRetry is how long to leave an agent that was told to go on.
	resumeRetry = time.Minute
)

// serviceWait is how long to leave an agent the service failed, by how many
// times it was already carried on.
var serviceWait = []time.Duration{time.Minute, 3 * time.Minute, 10 * time.Minute, 30 * time.Minute}

// resumes remembers what the pause checks did in this run of the daemon.
type resumes struct {
	mu    sync.Mutex
	tried map[domain.SessionID]time.Time
	lines map[domain.SessionID]string // the limit line already acted on
	began bool
}

func (r *resumes) mayTry(id domain.SessionID, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tried == nil {
		r.tried = map[domain.SessionID]time.Time{}
	}
	if now.Sub(r.tried[id]) < resumeRetry {
		return false
	}
	r.tried[id] = now
	return true
}

func (s *Server) autoResume() bool {
	return s.Sessions.Settings == nil || s.Sessions.Settings.AutoResume()
}

// turnFailed handles the end of a turn in an error (Claude Code's
// StopFailure): a usage limit pauses the agent until it resets, a passing
// error of the service for a short while; anything else needs you.
func (s *Server) turnFailed(ctx context.Context, id domain.SessionID, d claudecode.HookDetail) {
	x, err := s.Sessions.Store.Get(ctx, id)
	if err != nil {
		return
	}
	now := time.Now()
	text := strings.Join(strings.Fields(d.Message), " ")
	resets, hit := limits.Hit(d.Message, now)
	switch {
	case hit:
		_, _ = s.Sessions.Lifecycle.Pause(ctx, id, s.limitPause(x, text, resets, now))
	case d.Error == "rate_limit" && !strings.Contains(strings.ToLower(text), "spend limit") && !strings.Contains(strings.ToLower(text), "usage credits"),
		d.Error == "server_error", d.Error == "unknown", d.Error == "":
		wait := serviceWait[min(x.Carried, len(serviceWait)-1)]
		_, _ = s.Sessions.Lifecycle.Pause(ctx, id, domain.Pause{Kind: domain.PauseService, Text: domain.Clip(text, 200), Until: now.Add(wait), Held: !s.autoResume(), GaveUp: x.Carried >= maxCarried})
	case d.Error == "authentication_failed":
		_, _ = s.Sessions.Lifecycle.ApplyHook(ctx, id, domain.ActivityWaiting, signedOutNote(x))
	default:
		if text == "" {
			text = strings.ReplaceAll(d.Error, "_", " ")
		}
		_, _ = s.Sessions.Lifecycle.ApplyHook(ctx, id, domain.ActivityWaiting, "Stopped with an error: "+domain.Clip(text, 300))
	}
}

// limitPause is the pause for a usage limit: until the time the CLI gave,
// else the one the plan's windows give, else a guess.
func (s *Server) limitPause(x domain.Session, text string, resets, now time.Time) domain.Pause {
	p := domain.Pause{Kind: domain.PauseLimit, Text: domain.Clip(text, 200), Until: resets, Held: !s.autoResume(), GaveUp: x.Carried >= maxCarried}
	if p.Until.IsZero() {
		if x.IsCodex() {
			p.Until = limits.Codex(limits.CodexHome(), now).Full()
		} else if s.DataDir != "" {
			p.Until = limits.Claude(s.DataDir, now).Full()
		}
	}
	if !p.Until.After(now.Add(-time.Hour)) {
		p.Until, p.Guess = now.Add(guessWait), true
	}
	return p
}

var (
	// Claude Code's footer while it waits for the reset, newest wording first.
	itselfRE  = regexp.MustCompile(`(?i)^(continuing (automatically|shortly)|usage limit reached .*set to continue automatically)`)
	notSelfRE = regexp.MustCompile(`(?i)^(automatic continue (was )?(cancelled|canceled|stopped|turned off)|your usage limit has reset)`)
	busyRE    = regexp.MustCompile(`(?i)esc to interrupt`)
)

// limitOnScreen reads the bottom of an agent's screen: the line that says its
// limit was reached, and whether the CLI carries on by itself.
func limitOnScreen(screen string, now time.Time) (line string, resets time.Time, itself, hit bool) {
	lines := strings.Split(strings.TrimRight(screen, "\n "), "\n")
	if len(lines) > 18 {
		lines = lines[len(lines)-18:]
	}
	for _, l := range lines {
		t := strings.TrimLeft(l, " \t│┃|⎿└●○⚠■✗×•*-!>")
		if r, ok := limits.Hit(l, now); ok {
			hit, line = true, strings.TrimSpace(t)
			if !r.IsZero() {
				resets = r
			}
		}
		if itselfRE.MatchString(t) {
			itself = true
		} else if notSelfRE.MatchString(t) {
			itself = false
		}
	}
	return
}

// checkPaused keeps paused agents up to date from their screens, finds
// agents a limit stopped without a word (Codex, or an older Claude Code), and
// carries each on once its limit has reset.
func (s *Server) checkPaused(ctx context.Context, all []domain.Session, now time.Time) {
	for _, x := range all {
		if x.Terminated || x.Archived || x.Runtime == "" {
			continue
		}
		switch {
		case x.Resuming && x.Activity == domain.ActivityIdle && now.Sub(x.ActivityAt) > 2*time.Minute:
			// It never took up its task (a question at start, say): treat it
			// as any other idle agent.
			_, _ = s.Sessions.Store.Update(ctx, x.ID, func(c *domain.Session) error { c.Resuming = false; return nil })
		case x.Activity == domain.ActivityPaused:
			if screen, err := s.Sessions.Runtime.Screen(ctx, x.Runtime); err == nil && x.Paused != nil && x.Paused.Kind == domain.PauseLimit {
				_, resets, itself, hit := limitOnScreen(screen, now)
				better := hit && x.Paused.Guess && !resets.IsZero()
				if itself != x.Paused.Itself || better {
					p := *x.Paused
					p.Itself = itself
					if better {
						p.Until, p.Guess = resets, false
					}
					if y, err := s.Sessions.Lifecycle.Pause(ctx, x.ID, p); err == nil {
						x = y
					}
				}
			}
			s.carryOnWhenDue(ctx, x, now)
		case x.Activity == domain.ActivityExited && x.CutOff && x.Paused != nil:
			s.carryOnWhenDue(ctx, x, now)
		case x.Activity == domain.ActivityActive && now.Sub(x.ActivityAt) > 20*time.Second,
			x.Activity == domain.ActivityIdle && (x.IsCodex() || x.ViaTerminal()):
			screen, err := s.Sessions.Runtime.Screen(ctx, x.Runtime)
			if err != nil || busyRE.MatchString(screen) {
				continue
			}
			line, resets, itself, hit := limitOnScreen(screen, now)
			s.resumed.mu.Lock()
			if s.resumed.lines == nil {
				s.resumed.lines = map[domain.SessionID]string{}
			}
			was := s.resumed.lines[x.ID]
			s.resumed.lines[x.ID] = line
			s.resumed.mu.Unlock()
			if !hit || line == was {
				continue // (an old line, still on the screen after it went on)
			}
			p := s.limitPause(x, line, resets, now)
			p.Itself = itself
			_, _ = s.Sessions.Lifecycle.Pause(ctx, x.ID, p)
		}
	}
}

// carryOnWhenDue carries x on if its pause is over and nothing holds it.
func (s *Server) carryOnWhenDue(ctx context.Context, x domain.Session, now time.Time) {
	p := x.Paused
	if p == nil || p.Held || p.GaveUp || !s.autoResume() {
		return
	}
	margin := resumeMargin
	if p.Itself && x.Activity == domain.ActivityPaused {
		margin = selfMargin
	}
	if p.Kind == domain.PauseService {
		margin = 0
	}
	if now.Before(p.Until.Add(margin)) || !s.resumed.mayTry(x.ID, now) {
		return
	}
	if err := s.carryOn(ctx, x); err != nil {
		s.Log.Warn("could not carry on", "agent", x.Name, "err", err)
		return
	}
	s.Log.Info("carried on", "agent", x.Name, "after", p.Kind)
}

func (s *Server) carryOn(ctx context.Context, x domain.Session) error {
	say, note := session.CarryOnAfterLimit, "Its usage limit reset: told it to carry on"
	switch {
	case x.Activity == domain.ActivityExited:
		say, note = session.CarryOnAfterRestart, "Its usage limit reset: opened again to carry on"
	case x.Paused != nil && x.Paused.Kind == domain.PauseService:
		say, note = session.CarryOnAfterError, "Told it to carry on after the error"
	}
	return s.Sessions.CarryOn(ctx, x, say, note)
}

// ----- after a restart -----

func (s *Server) aliveFile() string {
	if s.DataDir == "" {
		return ""
	}
	return filepath.Join(s.DataDir, "last-alive")
}

// lastAlive is when a daemon last ran here; zero when unknown.
func (s *Server) lastAlive() time.Time {
	if f := s.aliveFile(); f != "" {
		if st, err := os.Stat(f); err == nil {
			return st.ModTime()
		}
	}
	return time.Time{}
}

func (s *Server) markAlive(now time.Time) {
	if f := s.aliveFile(); f != "" {
		if os.Chtimes(f, now, now) != nil {
			_ = os.WriteFile(f, nil, 0o600)
		}
	}
}

// cutOffByRestart are the agents to open again on the daemon's first look:
// those in the middle of a step when everything stopped (the computer
// restarted, or Orbyte and its agents were quit). If any agent's terminal is
// still there, nothing of the sort happened: one that is gone then crashed or
// was quit on its own, and stays as it is.
func cutOffByRestart(all []domain.Session, began, lastAlive time.Time) []domain.Session {
	var out []domain.Session
	for _, x := range all {
		if x.Terminated || x.Archived || x.Runtime == "" || x.Resident {
			continue
		}
		if x.Activity != domain.ActivityExited {
			return nil
		}
		if !x.CutOff || x.Paused != nil {
			continue // (a paused one is opened when its limit resets)
		}
		// Found gone just now, or its last words came as the daemon stopped.
		if !x.ActivityAt.Before(began) || (!lastAlive.IsZero() && x.ActivityAt.After(lastAlive.Add(-2*time.Minute))) {
			out = append(out, x)
		}
	}
	return out
}

// reopenCutOff opens the agents a restart cut off, one after the other (each
// is a program starting up, and the computer may just be booting).
func (s *Server) reopenCutOff(ctx context.Context, began, lastAlive time.Time) {
	all, err := s.Sessions.Store.List(ctx)
	if err != nil || !s.autoResume() {
		return
	}
	cut := cutOffByRestart(all, began, lastAlive)
	if len(cut) == 0 {
		return
	}
	go func() {
		for _, x := range cut {
			if ctx.Err() != nil {
				return
			}
			if _, err := s.Sessions.Reopen(ctx, x, session.CarryOnAfterRestart, "Cut off by a restart: opened again to carry on"); err != nil {
				s.Log.Warn("could not open again after the restart", "agent", x.Name, "err", err)
				s.Sessions.Lifecycle.AddEvent(ctx, x.ID, "warning", "", "Could not open it again after the restart: "+err.Error())
				continue
			}
			s.Log.Info("opened again after a restart", "agent", x.Name)
			time.Sleep(2 * time.Second)
		}
	}()
}

// resumeRoutes: POST /api/v1/sessions/{ref}/resume with {"action":"now"},
// "hold" (do not carry on by itself) or "auto" (do, after all).
func (s *Server) resumeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/sessions/{ref}/resume", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Action string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		if x.Paused == nil {
			writeJSON(w, http.StatusConflict, errorBody{Error: fmt.Sprintf("%s is not paused", x.Name)})
			return
		}
		switch req.Action {
		case "now":
			s.resumed.mayTry(x.ID, time.Now()) // the timer leaves it alone for a moment
			err = s.carryOn(r.Context(), x)
		case "hold":
			if x.Paused.Itself && x.Activity == domain.ActivityPaused {
				err = s.Sessions.Runtime.Keys(r.Context(), x.Runtime, "Escape") // Claude Code's own wait
			}
			fallthrough
		case "auto":
			if err == nil {
				_, err = s.Sessions.Store.Update(r.Context(), x.ID, func(c *domain.Session) error {
					if c.Paused != nil {
						c.Paused.Held, c.Paused.GaveUp = req.Action == "hold", false
						if req.Action == "hold" {
							c.Paused.Itself = false
						} else {
							c.Carried = 0
						}
					}
					return nil
				})
			}
		default:
			err = errors.New("action is now, hold or auto")
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		x, _ = s.Sessions.Store.Get(r.Context(), x.ID)
		writeJSON(w, 200, s.dto(x))
	})
}
