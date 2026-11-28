// Package lifecycle is the only writer of activity facts. Hooks and runtime
// probes are observations; this package reduces them into durable facts.
package lifecycle

import (
	"context"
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
	return m.Store.Update(ctx, id, func(s *domain.Session) error {
		if s.Terminated {
			return nil
		}
		now := m.now()
		if s.Activity == domain.ActivityActive && a == domain.ActivityIdle {
			s.Turns++
		}
		s.Activity, s.ActivityAt, s.UpdatedAt = a, now, now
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
		case ProbeFailed:
			s.ProbeFailures++
		case ProbeDead:
			s.ProbeFailures = 0
			if s.Activity != domain.ActivityExited {
				now := m.now()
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
		s.Terminated, s.UpdatedAt = true, now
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
		s.PR, s.UpdatedAt = &p, m.now()
		return nil
	})
}

// RecordNudge remembers the signature of a CI failure already sent to the agent.
func (m Manager) RecordNudge(ctx context.Context, id domain.SessionID, sig string) error {
	_, err := m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.LastNudge = sig
		return nil
	})
	return err
}

// RecordComments remembers review comment ids already sent to the agent.
func (m Manager) RecordComments(ctx context.Context, id domain.SessionID, ids []string) error {
	_, err := m.Store.Update(ctx, id, func(s *domain.Session) error {
		have := map[string]bool{}
		for _, x := range s.SeenComments {
			have[x] = true
		}
		for _, x := range ids {
			if !have[x] {
				s.SeenComments = append(s.SeenComments, x)
			}
		}
		return nil
	})
	return err
}

// RecordConflict remembers the head commit a merge-conflict message was sent for.
func (m Manager) RecordConflict(ctx context.Context, id domain.SessionID, sha string) error {
	_, err := m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.LastConflict = sha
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
