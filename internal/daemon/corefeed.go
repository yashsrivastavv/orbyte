package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/session"
)

// coreFeed watches every worker and plan and tells the resident Core what
// changed, so Core can monitor the crew without polling.
type coreFeed struct {
	mu      sync.Mutex
	ready   bool
	workers map[domain.SessionID]workerSnap
	plans   map[string]domain.PlanStatus
	pending []string
	since   time.Time // when the oldest pending update arrived
	urgent  bool      // a pending update needs the user or Core now
}

// coreBatch is how long updates gather before Core hears them together, so
// a burst of changes is one message (and one Core turn), not one each.
const coreBatch = 20 * time.Second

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
				out = append(out, urgentMark+who+" is waiting for input"+question(s))
			case domain.StatusCIFailed:
				out = append(out, who+": CI failed on "+pr+"; the failing log was sent to "+s.Name+".")
			case domain.StatusConflict:
				out = append(out, who+": "+pr+" has merge conflicts; "+s.Name+" was asked to rebase.")
			case domain.StatusSignOff:
				out = append(out, who+" finished; its changes wait for the user's sign-off before QA or Review.")
			case domain.StatusPRReady:
				out = append(out, who+": "+pr+" is green and ready for review or merge.")
			case domain.StatusMerged:
				out = append(out, who+": "+pr+" was merged.")
			case domain.StatusPaused:
				if s.Paused != nil {
					out = append(out, who+" stopped at a usage limit or an error of the service; Orbyte carries it on around "+s.Paused.Until.Local().Format("Mon 15:04")+". Do not message it or start another agent for its work.")
				}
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

// urgentMark starts an update that should reach Core without waiting for
// the batch (removed before Core sees it).
const urgentMark = "!"

// question tells Core what an agent asks. The user answers it with the
// buttons in Core's chat, so Core must not send them to a terminal.
func question(s domain.Session) string {
	q := s.Asking
	if q == nil {
		q = s.Menu
	}
	if q == nil {
		return ". Read it with: orbyte peek " + s.Name
	}
	return fmt.Sprintf(": “%s” Options: %s. The user sees it with these options as buttons above this chat's message box: say what you suggest, and don't send them to a terminal. More: orbyte peek %s",
		q.Question, strings.Join(q.Options, " / "), s.Name)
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
	if len(s.feed.pending) == 0 && len(ev) > 0 {
		s.feed.since = time.Now()
	}
	for i, e := range ev {
		if strings.HasPrefix(e, urgentMark) {
			s.feed.urgent = true
			ev[i] = strings.TrimPrefix(e, urgentMark)
		}
	}
	s.feed.pending = append(s.feed.pending, ev...)
	if n := len(s.feed.pending); n > maxPending {
		s.feed.pending = append([]string{fmt.Sprintf("(%d older updates dropped)", n-maxPending)}, s.feed.pending[n-maxPending:]...)
	}
	pending := s.feed.pending
	batch := s.CoreBatch
	if batch <= 0 {
		batch = coreBatch
	}
	due := s.feed.urgent || time.Since(s.feed.since) >= batch
	s.feed.mu.Unlock()
	if len(pending) == 0 || !s.coreLive() || !due {
		return // held for the batch, or for your next message to Core (withCrewUpdates)
	}
	core, ok := s.Sessions.ResidentCore(ctx)
	if !ok || core.Activity.NeedsInput() || core.Activity == domain.ActivityPaused || core.Activity == domain.ActivityStarting {
		return // keep them until Core can read them
	}
	defer session.Typing(core.Runtime)()
	if s.Sessions.HasDraft(ctx, core) {
		return // you are typing to Core: never join an update onto your words
	}
	msg := "Orbyte update:\n- " + strings.Join(pending, "\n- ")
	if err := s.Sessions.Runtime.Send(ctx, core.Runtime, msg); err != nil {
		s.Log.Warn("core feed", "err", err)
		return
	}
	s.Sessions.Lifecycle.AddEvent(ctx, core.ID, "message", "Orbyte", strings.Join(pending, " · "))
	s.feed.mu.Lock()
	s.feed.pending = s.feed.pending[len(pending):]
	s.feed.urgent = false
	s.feed.since = time.Now()
	s.feed.mu.Unlock()
}

// Crew updates ride along with your next message to Core, in this block, so
// Core's chat stays a conversation with you. The chat view shows the block
// as one collapsed line.
const (
	updatesOpen  = "<crew-updates>"
	updatesClose = "</crew-updates>"
)

// withCrewUpdates returns your message to x with what changed in the crew
// since your last message to Core put first, and a function to call once it
// was sent. Messages to other agents, from agents, or with live updates on
// go as they are.
func (s *Server) withCrewUpdates(ctx context.Context, x domain.Session, from, text string) (string, func()) {
	noop := func() {}
	if x.Role != domain.RoleCore || !x.Resident || (from != "" && from != "You") || s.coreLive() {
		return text, noop
	}
	// A slash command (/compact, /model …) must stay the first thing typed,
	// or Claude Code takes it as an ordinary message.
	if strings.HasPrefix(strings.TrimSpace(text), "/") {
		return text, noop
	}
	s.feedCore(ctx) // pick up anything that changed since the last check
	s.feed.mu.Lock()
	pending := append([]string(nil), s.feed.pending...)
	s.feed.mu.Unlock()
	if len(pending) == 0 {
		return text, noop
	}
	msg := updatesOpen + "\n- " + strings.Join(pending, "\n- ") + "\n" + updatesClose + "\n\n" + text
	return msg, func() {
		s.feed.mu.Lock()
		if len(s.feed.pending) >= len(pending) {
			s.feed.pending = s.feed.pending[len(pending):]
		}
		s.feed.mu.Unlock()
	}
}

// SplitCrewUpdates separates the crew updates Orbyte put before a message
// to Core from what you wrote. Live "Orbyte update" messages are all updates.
func SplitCrewUpdates(text string) (updates []string, rest string) {
	switch {
	case strings.HasPrefix(text, updatesOpen):
		end := strings.Index(text, updatesClose)
		if end < 0 {
			return nil, text
		}
		body := text[len(updatesOpen):end]
		rest = strings.TrimSpace(text[end+len(updatesClose):])
		for _, l := range strings.Split(body, "\n") {
			if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "- ")); l != "" {
				updates = append(updates, l)
			}
		}
		return updates, rest
	case strings.HasPrefix(strings.ToLower(text), "orbyte update:"):
		for _, l := range strings.Split(strings.TrimPrefix(text, "Orbyte update:"), "\n") {
			if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "- ")); l != "" {
				updates = append(updates, l)
			}
		}
		return updates, ""
	}
	return nil, text
}
