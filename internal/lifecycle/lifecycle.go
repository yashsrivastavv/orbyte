// Package lifecycle is the only writer of activity facts. Hooks and runtime
// probes are observations; this package reduces them into durable facts.
package lifecycle

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

// Manager reduces observations into session facts.
type Manager struct {
	Store store.Store
	Now   func() time.Time
}

func (m Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// ApplyActivity records what the agent reported through a hook.
// Reports for a terminated session are ignored.
func (m Manager) ApplyActivity(ctx context.Context, id domain.SessionID, a domain.Activity) (domain.Session, error) {
	return m.ApplyHook(ctx, id, a, "")
}

// ApplyHook records activity plus what the agent needs from a person, and
// notes in its history when it starts needing someone or finishes a turn.
func (m Manager) ApplyHook(ctx context.Context, id domain.SessionID, a domain.Activity, attention string) (domain.Session, error) {
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		if s.Terminated {
			return nil
		}
		now := m.now()
		if s.Activity == domain.ActivityPaused && a != domain.ActivityActive && a != domain.ActivityExited && !(a == domain.ActivityBlocked) {
			// "Idle" and "waiting" notices also come while it waits for its
			// usage limit: it is still paused.
			return nil
		}
		if a == domain.ActivityExited && (s.Activity == domain.ActivityActive || s.Activity == domain.ActivityPaused || s.Activity == domain.ActivityBlocked) {
			s.CutOff = true // it had not finished
		}
		if a == domain.ActivityActive {
			s.CutOff, s.Resuming, s.Paused = false, false, nil
		}
		if a.NeedsInput() {
			s.Paused = nil // it got far enough to ask for something
		}
		if s.Asking != nil {
			// Claude's hooks report: the startup menu is behind us.
			if s.Attention == askingText(s.Asking) {
				s.Attention = ""
			}
			s.Asking = nil
		}
		if a == domain.ActivityActive && s.SignOff != nil {
			// Back at work (you asked for changes, or it carried on): the
			// summary you were shown is out of date.
			s.PastSignOff, s.SignOff = s.SignOff, nil
		}
		if s.Activity == domain.ActivityActive && a == domain.ActivityIdle {
			s.Turns++
			s.Carried = 0
			s.AddEvent("turn", "", "Finished its turn")
		}
		if s.Activity == domain.ActivityBlocked && a == domain.ActivityWaiting && s.Attention != "" {
			// Claude Code sends a generic "needs your permission" notification
			// right after the permission request that already named the tool.
			s.ActivityAt, s.UpdatedAt = now, now
			return nil
		}
		if a.NeedsInput() {
			if attention == "" {
				attention = "Waiting for your input"
			}
			if !s.Activity.NeedsInput() || s.Attention != attention {
				s.AddEvent("needs", "", attention)
			}
			s.Attention = attention
		} else {
			s.Attention = ""
			s.Menu = nil
		}
		s.Activity, s.ActivityAt, s.UpdatedAt = a, now, now
		return nil
	})
}

// NoteSent remembers who is about to send a message, before it is typed: the
// agent can write it to its transcript while Orbyte is still typing, and the
// chat must know then that the words are yours. sent is the text the agent
// receives, logged your own words in it.
func (m Manager) NoteSent(ctx context.Context, id domain.SessionID, from, logged, sent string) {
	_, _ = m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.NoteSent(from, sent)
		if logged != sent {
			s.NoteSent(from, logged)
		}
		return nil
	})
}

// AddEvent appends a line to a session's history.
func (m Manager) AddEvent(ctx context.Context, id domain.SessionID, kind, from, text string) {
	_, _ = m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.AddEvent(kind, from, text)
		return nil
	})
}

// ProbeResult is what the reaper saw when it checked a runtime.
type ProbeResult int

const (
	ProbeAlive  ProbeResult = iota
	ProbeDead               // runtime confirmed gone
	ProbeFailed             // the probe itself failed: unknown, not dead
)

// exitGrace is how long a terminal may outlive its agent's "session ended".
const exitGrace = 8 * time.Second

// ApplyProbe records a liveness probe. Only a confirmed-dead runtime moves the
// session to exited; a failed probe is counted and nothing else changes.
func (m Manager) ApplyProbe(ctx context.Context, id domain.SessionID, r ProbeResult) (domain.Session, error) {
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		if s.Terminated {
			return nil
		}
		switch r {
		case ProbeAlive:
			s.ProbeFailures = 0
			if now := m.now(); s.Activity == domain.ActivityExited && now.Sub(s.ActivityAt) > exitGrace {
				// Its terminal closes when it exits, so it did not: the "session
				// ended" came from another Claude Code started inside its folder
				// (a hook, a plugin, claude -p), or it went on after one.
				s.Activity = domain.ActivityIdle
				if s.Turns == 0 {
					s.Activity = domain.ActivityStarting
				}
				s.CutOff = false
				s.ActivityAt, s.UpdatedAt = now, now
			}
		case ProbeFailed:
			s.ProbeFailures++
		case ProbeDead:
			s.ProbeFailures = 0
			if s.Activity != domain.ActivityExited {
				now := m.now()
				s.CutOff = s.CutOff || s.Resuming || s.Activity == domain.ActivityActive || s.Activity == domain.ActivityPaused || s.Activity == domain.ActivityBlocked
				s.Activity, s.ActivityAt, s.UpdatedAt = domain.ActivityExited, now, now
			}
		}
		return nil
	})
}

// MarkTerminated ends a session for good (user kill or failed spawn).
func (m Manager) MarkTerminated(ctx context.Context, id domain.SessionID) (domain.Session, error) {
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		now := m.now()
		if !s.Terminated {
			s.AddEvent("stopped", "", "Stopped")
		}
		s.Terminated, s.UpdatedAt, s.Attention = true, now, ""
		if s.Activity != domain.ActivityExited {
			s.Activity, s.ActivityAt = domain.ActivityExited, now
		}
		return nil
	})
}

// ApplyPR records the latest observation of the session's PR. PR facts are
// kept for terminated sessions too, so a merged PR still shows as merged.
func (m Manager) ApplyPR(ctx context.Context, id domain.SessionID, pr domain.PullRequest) (domain.Session, error) {
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		p := pr
		prEvents(s, s.PR, &p)
		s.PR, s.UpdatedAt = &p, m.now()
		return nil
	})
}

// AdoptPR makes pr the session's PR in place of the one it had (or none):
// a PR opened for the agent's work from another branch, or a new PR after
// its last one was merged or closed. Its branch becomes where the agent's
// work goes.
func (m Manager) AdoptPR(ctx context.Context, id domain.SessionID, pr domain.PullRequest) (domain.Session, error) {
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		p := pr
		prEvents(s, nil, &p)
		if p.HeadBranch != "" && !p.Fork && p.HeadBranch != s.Branch {
			s.PushTo = p.HeadBranch
		}
		s.PR, s.UpdatedAt = &p, m.now()
		s.LastNudge, s.LastConflict = "", ""
		return nil
	})
}

// RecordNudge remembers the signature of a CI failure already sent to the agent.
func (m Manager) RecordNudge(ctx context.Context, id domain.SessionID, sig string) error {
	_, err := m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.LastNudge = sig
		s.AddEvent("ci", "Orbyte", "Sent the failing CI logs to fix")
		return nil
	})
	return err
}

// TrackComments records PR comments as sent to the agent (or, with sent
// false, as known but not sent), and notes what was forwarded in the history.
func (m Manager) TrackComments(ctx context.Context, id domain.SessionID, cs []domain.ReviewComment, sent bool) error {
	_, err := m.Store.Update(ctx, id, func(s *domain.Session) error {
		now := m.now()
		seen := map[string]bool{}
		for _, x := range s.SeenComments {
			seen[x] = true
		}
		var lines []string
		for _, c := range cs {
			i := commentIndex(s, c.ID)
			if i < 0 {
				s.Comments = append(s.Comments, domain.PRComment{ReviewComment: c})
				i = len(s.Comments) - 1
			}
			if sent && s.Comments[i].SentAt.IsZero() {
				s.Comments[i].SentAt, s.Comments[i].SentTurn = now, s.Turns
				if !seen[c.ID] {
					s.SeenComments = append(s.SeenComments, c.ID)
					seen[c.ID] = true
				}
				where := ""
				if w := c.Where(); w != "" {
					where = " on " + w
				}
				lines = append(lines, fmt.Sprintf("PR comment from %s%s: %s", c.From(), where, c.Text()))
			}
		}
		if len(s.Comments) > domain.MaxTrackedComments {
			s.Comments = s.Comments[len(s.Comments)-domain.MaxTrackedComments:]
		}
		if len(lines) > 0 {
			s.AddEvent("review", "Orbyte", strings.Join(lines, "\n"))
		}
		return nil
	})
	return err
}

func commentIndex(s *domain.Session, id string) int {
	for i := range s.Comments {
		if s.Comments[i].ID == id {
			return i
		}
	}
	return -1
}

// RecordConflict remembers the head commit a merge-conflict message was sent for.
func (m Manager) RecordConflict(ctx context.Context, id domain.SessionID, sha string) error {
	_, err := m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.LastConflict = sha
		s.AddEvent("conflict", "Orbyte", "Asked to resolve a merge conflict with the base branch")
		return nil
	})
	return err
}

// SetTranscript records the transcript the agent writes now, if it changed.
func (m Manager) SetTranscript(ctx context.Context, id domain.SessionID, path string) error {
	cur, err := m.Store.Get(ctx, id)
	if err != nil || cur.Transcript == path {
		return err
	}
	_, err = m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.Transcript = path
		return nil
	})
	return err
}

// ApplyUsage records token usage read from one of the session's transcripts.
func (m Manager) ApplyUsage(ctx context.Context, id domain.SessionID, transcript string, u domain.Usage) error {
	_, err := m.Store.Update(ctx, id, func(s *domain.Session) error {
		if s.Transcripts == nil {
			s.Transcripts = map[string]domain.Usage{}
		}
		s.Transcripts[transcript] = u
		return nil
	})
	return err
}

// prEvents notes the changes worth a line in the history.
func prEvents(s *domain.Session, old, cur *domain.PullRequest) {
	kind := "PR"
	if cur.Provider == "gitlab" {
		kind = "MR"
	}
	if old == nil {
		s.AddEvent("pr", "", fmt.Sprintf("Opened %s #%d: %s", kind, cur.Number, cur.Title))
		old = &domain.PullRequest{}
	}
	if cur.State == domain.PRMerged && old.State != domain.PRMerged {
		s.AddEvent("merged", "", fmt.Sprintf("%s #%d merged", kind, cur.Number))
	}
	if cur.CI != old.CI {
		switch cur.CI {
		case domain.CIFailing:
			s.AddEvent("ci", "", "CI failing: "+strings.Join(checkNames(cur.FailedChecks()), ", "))
		case domain.CIPassing:
			s.AddEvent("ci", "", "CI passing")
		}
	}
	if cur.Conflict && !old.Conflict {
		s.AddEvent("conflict", "", "Merge conflict with the base branch")
	}
}

func checkNames(cs []domain.Check) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

// ClearStaleWaiting fixes sessions marked "needs you" by Orbyte versions that
// counted Claude's idle prompt as a request. Those carry no reason; a real
// request always records one. Returns how many were fixed.
func (m Manager) ClearStaleWaiting(ctx context.Context) int {
	all, err := m.Store.List(ctx)
	if err != nil {
		return 0
	}
	n := 0
	for _, x := range all {
		if x.Terminated || x.Activity != domain.ActivityWaiting || x.Attention != "" {
			continue
		}
		if _, err := m.Store.Update(ctx, x.ID, func(s *domain.Session) error {
			s.Activity = domain.ActivityIdle
			return nil
		}); err == nil {
			n++
		}
	}
	return n
}

// SetAsking records the menu Claude Code shows before the agent runs, or
// (with nil) that it is gone. It is what the person sees and answers.
func (m Manager) SetAsking(ctx context.Context, id domain.SessionID, a *domain.Asking) (domain.Session, error) {
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		if s.Terminated {
			return nil
		}
		now := m.now()
		switch {
		case a == nil && s.Asking == nil:
			return nil
		case a == nil:
			if s.Attention == askingText(s.Asking) {
				s.Attention = ""
			}
			s.Asking = nil
		case s.Asking.Same(a):
			return nil
		default:
			a.At = now
			again := s.Asking != nil && s.Asking.Question == a.Question // a box was ticked
			s.Asking = a
			s.Attention = askingText(a)
			if !again {
				s.ActivityAt = now
				s.AddEvent("needs", "", s.Attention)
			}
		}
		s.UpdatedAt = now
		return nil
	})
}

// SetMenu records the menu on screen of an agent that waits on you, or
// clears it (nil).
func (m Manager) SetMenu(ctx context.Context, id domain.SessionID, a *domain.Asking) (domain.Session, error) {
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		if a != nil && (s.Terminated || !s.Activity.NeedsInput()) {
			a = nil
		}
		if a == nil && s.Menu == nil {
			return nil
		}
		if a.Same(s.Menu) {
			return nil
		}
		if a != nil {
			a.At = m.now()
		}
		s.Menu = a
		s.UpdatedAt = m.now()
		return nil
	})
}

func askingText(a *domain.Asking) string {
	if a == nil {
		return ""
	}
	return "Claude Code asks: " + a.Question
}

// Pause records that a usage limit (or an error of the service) stopped the
// agent in the middle of its task. Learning more about the same pause (its
// reset time, that Claude Code carries on by itself) updates it.
func (m Manager) Pause(ctx context.Context, id domain.SessionID, p domain.Pause) (domain.Session, error) {
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		if s.Terminated || s.Activity == domain.ActivityExited {
			return nil
		}
		now := m.now()
		if p.At.IsZero() {
			p.At = now
		}
		if old := s.Paused; old != nil && s.Activity == domain.ActivityPaused {
			p.At, p.Held, p.GaveUp = old.At, old.Held, old.GaveUp
			if p.Guess && !old.Guess {
				p.Until, p.Guess = old.Until, false
			}
			if p.Text == "" {
				p.Text = old.Text
			}
			s.Paused, s.UpdatedAt = &p, now
			return nil
		}
		s.Paused, s.Resuming = &p, false
		s.Activity, s.ActivityAt, s.UpdatedAt, s.Attention = domain.ActivityPaused, now, now, ""
		why := "Stopped at its usage limit"
		if p.Kind == domain.PauseService {
			why = "Stopped: the service had an error"
		}
		if p.Text != "" {
			why += " (" + p.Text + ")"
		}
		s.AddEvent("paused", "", why)
		return nil
	})
}

// Quit records that someone closed the agent in its own terminal: nothing
// carries it on by itself.
func (m Manager) Quit(ctx context.Context, id domain.SessionID) {
	_, _ = m.Store.Update(ctx, id, func(s *domain.Session) error {
		if s.Activity == domain.ActivityExited {
			s.CutOff, s.Paused = false, nil
		}
		return nil
	})
}
