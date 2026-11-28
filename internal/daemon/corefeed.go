package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// coreFeed watches every worker and plan and tells the resident Core what
// changed, so Core can monitor the crew without polling.
type coreFeed struct {
	mu      sync.Mutex
	ready   bool
	workers map[domain.SessionID]workerSnap
	plans   map[string]domain.PlanStatus
	pending []string
}

type workerSnap struct {
	status domain.Status
	turns  int
	nudge  string
	seen   int
}

const maxPending = 40

// events compares the crew with the last snapshot and returns what changed.
func (f *coreFeed) events(sessions []domain.Session, plans []domain.Plan) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	first := !f.ready
	if first {
		f.workers, f.plans, f.ready = map[domain.SessionID]workerSnap{}, map[string]domain.PlanStatus{}, true
	}
	var out []string
	for _, s := range sessions {
		if s.Role == domain.RoleCore {
			continue
		}
		now := workerSnap{status: s.Status(), turns: s.Turns, nudge: s.LastNudge, seen: len(s.SeenComments)}
		prev, known := f.workers[s.ID]
		f.workers[s.ID] = now
		if first || !known {
			continue
		}
		who := fmt.Sprintf("%s (%s%s)", s.Name, s.Role.Label(), mission(s))
		pr := ""
		if s.PR != nil {
			kind := "PR #"
			if s.PR.Provider == "gitlab" {
				kind = "MR !"
			}
			pr = fmt.Sprintf("%s%d", kind, s.PR.Number)
		}
		if now.status != prev.status {
			switch now.status {
			case domain.StatusNeedsInput:
				out = append(out, who+" is waiting for input. Read it with: orbyte peek "+s.Name)
			case domain.StatusCIFailed:
				out = append(out, who+": CI failed on "+pr+"; the failing log was sent to "+s.Name+".")
			case domain.StatusConflict:
				out = append(out, who+": "+pr+" has merge conflicts; "+s.Name+" was asked to rebase.")
			case domain.StatusPRReady:
				out = append(out, who+": "+pr+" is green and ready for review or merge.")
			case domain.StatusMerged:
				out = append(out, who+": "+pr+" was merged.")
			case domain.StatusExited:
				out = append(out, who+" exited.")
			case domain.StatusPROpen, domain.StatusCIPending:
				if prev.status != domain.StatusPROpen && prev.status != domain.StatusCIPending && pr != "" && (s.PR.CI == domain.CIPending || s.PR.CI == domain.CINone) {
					out = append(out, who+" opened "+pr+"; CI is running.")
				}
			}
		}
		if now.turns > prev.turns && now.status == domain.StatusIdle {
			out = append(out, who+" finished its turn and is idle. Check with: orbyte peek "+s.Name)
		}
		if now.seen > prev.seen {
			out = append(out, fmt.Sprintf("%s received %d new review comment(s) on %s.", who, now.seen-prev.seen, pr))
		}
	}
	for _, p := range plans {
		prev, known := f.plans[p.Key]
		f.plans[p.Key] = p.Status
		if first || (known && prev == p.Status) {
			continue
		}
		switch p.Status {
		case domain.PlanProposed:
			out = append(out, fmt.Sprintf("Plan %s is ready for approval (%d tasks). See: orbyte plan show %s", p.Key, len(p.Tasks), p.Key))
		case domain.PlanDone:
			out = append(out, "Plan "+p.Key+" is done: every task finished.")
		case domain.PlanFailed:
			out = append(out, "Plan "+p.Key+" failed. See: orbyte plan show "+p.Key)
		}
	}
	return out
}

func mission(s domain.Session) string {
	if s.Mission == "" {
		return ""
	}
	return ", " + s.Mission
}

// feedCore delivers pending updates to the resident Core when it can take them.
func (s *Server) feedCore(ctx context.Context) {
	all, err := s.Sessions.Store.List(ctx)
	if err != nil {
		return
	}
	plans, _ := s.Sessions.Store.ListPlans(ctx)
	ev := s.feed.events(all, plans)
	s.feed.mu.Lock()
	s.feed.pending = append(s.feed.pending, ev...)
	if n := len(s.feed.pending); n > maxPending {
		s.feed.pending = append([]string{fmt.Sprintf("(%d older updates dropped)", n-maxPending)}, s.feed.pending[n-maxPending:]...)
	}
	pending := s.feed.pending
	s.feed.mu.Unlock()
	if len(pending) == 0 {
		return
	}
	core, ok := s.Sessions.ResidentCore(ctx)
	if !ok || core.Activity.NeedsInput() || core.Activity == domain.ActivityStarting {
		return // keep them until Core can read them
	}
	msg := "ORBYTE update:\n- " + strings.Join(pending, "\n- ")
	if err := s.Sessions.Runtime.Send(ctx, core.Runtime, msg); err != nil {
		s.Log.Warn("core feed", "err", err)
		return
	}
	s.Sessions.Lifecycle.AddEvent(ctx, core.ID, "message", "ORBYTE", strings.Join(pending, " · "))
	s.feed.mu.Lock()
	s.feed.pending = s.feed.pending[len(pending):]
	s.feed.mu.Unlock()
}
