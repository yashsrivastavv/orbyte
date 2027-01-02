package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// wrapUpAfter is how long a merged agent is left to finish its last reply.
const wrapUpAfter = 2 * time.Minute

// wrapUpLoop wraps up agents whose pull request was merged.
func (s *Server) wrapUpLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.WrapUpMerged(ctx, time.Now())
		}
	}
}

// WrapUpMerged stops each Dev agent whose PR is merged, with its QA and
// Review agents, and removes their worktrees when they have nothing
// uncommitted (branches stay). It waits until the agent is quiet and two
// minutes have passed since the merge, and leaves alone an agent that was
// given more to do after it (a revert, a follow-up PR). Settings › Agents ›
// "Wrap up agents when their PR merges" turns it off.
func (s *Server) WrapUpMerged(ctx context.Context, now time.Time) []domain.SessionID {
	if st := s.Sessions.Settings; st != nil && !st.WrapUp() {
		return nil
	}
	all, err := s.Sessions.Store.List(ctx)
	if err != nil {
		return nil
	}
	var done []domain.SessionID
	for _, x := range all {
		if !mergedAndQuiet(x, now) {
			continue
		}
		var stopped []string
		for _, h := range all {
			if h.ReviewOf != x.ID || h.Terminated || h.Resident {
				continue
			}
			if r, err := s.Sessions.Kill(ctx, string(h.ID), true); err != nil {
				s.Log.Warn("wrap up: stop helper", "agent", h.Name, "err", err)
			} else {
				stopped = append(stopped, h.Name+keptNote(r.WorktreeNote))
			}
		}
		r, err := s.Sessions.Kill(ctx, string(x.ID), true)
		if err != nil {
			s.Log.Warn("wrap up", "agent", x.Name, "err", err)
			continue
		}
		text := fmt.Sprintf("%s merged: wrapped up. Stopped %s", prName(x.PR), x.Name)
		if len(stopped) > 0 {
			text += " and " + strings.Join(stopped, ", ")
		}
		switch {
		case r.WorktreeRemoved:
			text += "; removed the worktree (the branch stays)"
		case r.WorktreeNote != "":
			text += "; " + r.WorktreeNote
		}
		_, _ = s.Sessions.Store.Update(ctx, x.ID, func(cur *domain.Session) error {
			cur.AddEvent("wrapped", "Orbyte", text+".")
			return nil
		})
		s.Log.Info("wrapped up", "agent", x.Name, "pr", x.PR.Number, "helpers", len(stopped))
		done = append(done, x.ID)
	}
	return done
}

// mergedAndQuiet: a running Dev whose PR is merged, quiet for wrapUpAfter
// since, and not given anything new to do after the merge.
func mergedAndQuiet(x domain.Session, now time.Time) bool {
	if x.Role != domain.RoleDev || x.ReviewOf != "" || x.Resident || x.Terminated || x.Archived || x.PR == nil || x.PR.State != domain.PRMerged {
		return false
	}
	if x.Activity == domain.ActivityActive || x.Activity == domain.ActivityPaused || x.Activity.NeedsInput() {
		return false
	}
	at := x.UpdatedAt
	for _, e := range x.Events {
		if e.Kind == "merged" {
			at = e.At
		}
	}
	if now.Sub(at) < wrapUpAfter {
		return false
	}
	for _, e := range x.Events {
		if e.Kind == "message" && e.At.After(at) {
			return false // given more to do after the merge
		}
	}
	return true
}

func keptNote(note string) string {
	if note == "" {
		return ""
	}
	return " (" + note + ")"
}

func prName(pr *domain.PullRequest) string {
	if pr.Provider == "gitlab" {
		return fmt.Sprintf("MR !%d", pr.Number)
	}
	return fmt.Sprintf("PR #%d", pr.Number)
}
