package daemon

import (
	"context"
	"fmt"
	"sync"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/notify"
)

// alertFeed turns changes in the crew into notifications: an agent that
// needs you, a PR ready to merge, a plan to review, an agent that stopped by
// itself. The first look only records what is there, so starting the daemon
// never replays old news.
type alertFeed struct {
	mu        sync.Mutex
	ready     bool
	status    map[domain.SessionID]domain.Status
	attention map[domain.SessionID]string
	plans     map[string]domain.PlanStatus
}

func (f *alertFeed) notes(sessions []domain.Session, plans []domain.Plan, link func(string) string) []notify.Note {
	f.mu.Lock()
	defer f.mu.Unlock()
	first := !f.ready
	if first {
		f.ready = true
		f.status = map[domain.SessionID]domain.Status{}
		f.attention = map[domain.SessionID]string{}
		f.plans = map[string]domain.PlanStatus{}
	}
	var out []notify.Note
	for _, s := range sessions {
		st := s.Status()
		was, known := f.status[s.ID]
		wasAttention := f.attention[s.ID]
		f.status[s.ID], f.attention[s.ID] = st, s.Attention
		if first || s.Archived || (known && was == st && wasAttention == s.Attention) {
			continue
		}
		who := s.Name + mission(s)
		switch {
		case st == domain.StatusNeedsInput && (was != st || wasAttention != s.Attention):
			body := s.Attention
			if body == "" {
				body = "Waiting for your answer"
			}
			out = append(out, notify.Note{Title: s.Name + " needs you", Body: body + " (" + who + ")",
				Urgent: true, Tag: "raising_hand", Link: link("/m/" + string(s.ID))})
		case st == domain.StatusSignOff && was != st && s.SignOff != nil:
			out = append(out, notify.Note{Title: s.Name + " is done: approve its changes",
				Body:   fmt.Sprintf("%d commit(s), +%d −%d (%s). Approve to send it to QA and Review, or ask for changes.", len(s.SignOff.Commits)+s.SignOff.More, s.SignOff.Added, s.SignOff.Deleted, who),
				Urgent: true, Tag: "memo", Link: link("/m/" + string(s.ID))})
		case st == domain.StatusPRReady && was != st && s.PR != nil:
			out = append(out, notify.Note{Title: "Ready to merge: " + s.PR.Title,
				Body: fmt.Sprintf("#%d by %s: CI passed", s.PR.Number, who), Tag: "white_check_mark", Link: link("/m/" + string(s.ID))})
		case st == domain.StatusMerged && was != st && s.PR != nil:
			out = append(out, notify.Note{Title: "Merged: " + s.PR.Title, Body: fmt.Sprintf("#%d by %s", s.PR.Number, who), Tag: "tada"})
		case st == domain.StatusExited && known && was != st && !s.Terminated:
			out = append(out, notify.Note{Title: s.Name + " stopped", Body: "Its Claude Code session exited (" + who + "). Open it to restart or take over.",
				Urgent: true, Tag: "warning", Link: link("/m/" + string(s.ID))})
		}
	}
	for _, p := range plans {
		was, known := f.plans[p.Key]
		f.plans[p.Key] = p.Status
		if first || (known && was == p.Status) {
			continue
		}
		switch p.Status {
		case domain.PlanProposed:
			body := p.Summary
			if body == "" {
				body = fmt.Sprintf("%d tasks", len(p.Tasks))
			}
			out = append(out, notify.Note{Title: "Plan " + p.Key + " needs your review", Body: body, Tag: "clipboard", Link: link("/p/" + p.Key)})
		case domain.PlanFailed:
			out = append(out, notify.Note{Title: "Plan " + p.Key + " failed", Body: p.Summary, Urgent: true, Tag: "warning", Link: link("/p/" + p.Key)})
		}
	}
	return out
}

// alert sends what changed since the last look.
func (s *Server) alert(ctx context.Context, sessions []domain.Session) {
	if s.Notifier == nil {
		return
	}
	plans, _ := s.Sessions.Store.ListPlans(ctx)
	for _, n := range s.alerts.notes(sessions, plans, s.phoneLink) {
		s.Notifier.Send(ctx, n)
	}
}

// phoneLink is a link into the phone app for a path, or "" without one.
func (s *Server) phoneLink(path string) string {
	base := s.phoneURL()
	if base == "" {
		return ""
	}
	return base + path
}
