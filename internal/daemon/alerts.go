package daemon

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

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
	var paused []domain.Session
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
				Urgent: true, Tag: "raising_hand", Link: link("/m/" + string(s.ID)), About: string(s.ID)})
		case st == domain.StatusSignOff && was != st && s.SignOff != nil:
			out = append(out, notify.Note{Title: s.Name + " is done: approve its changes",
				Body:   fmt.Sprintf("%s (%s). Approve to send it to QA and Review, or ask for changes.", s.SignOff.Line(-1), who),
				Urgent: true, Tag: "memo", Link: link("/m/" + string(s.ID))})
		case st == domain.StatusPRReady && was != st && s.PR != nil:
			why := "CI passed"
			if s.PR.CI != domain.CIPassing {
				why = "you signed off and there is no pipeline"
			}
			out = append(out, notify.Note{Title: "Ready to merge: " + s.PR.Title,
				Body: fmt.Sprintf("#%d by %s: %s", s.PR.Number, who, why), Tag: "white_check_mark", Link: link("/m/" + string(s.ID))})
		case st == domain.StatusMerged && was != st && s.PR != nil:
			out = append(out, notify.Note{Title: "Merged: " + s.PR.Title, Body: fmt.Sprintf("#%d by %s", s.PR.Number, who), Tag: "tada"})
		case st == domain.StatusPaused && was != st && s.Paused != nil && s.Paused.Kind == domain.PauseLimit:
			paused = append(paused, s)
		case st == domain.StatusExited && known && was != st && !s.Terminated:
			out = append(out, notify.Note{Title: s.Name + " stopped", Body: "Its Claude Code session exited (" + who + "). Open it to restart or take over.",
				Urgent: true, Tag: "warning", Link: link("/m/" + string(s.ID))})
		}
	}
	// One limit stops the whole crew: one notification for all of them.
	if len(paused) > 0 {
		names := make([]string, len(paused))
		until := paused[0].Paused.Until
		for i, s := range paused {
			names[i] = s.Name
			if s.Paused.Until.Before(until) {
				until = s.Paused.Until
			}
		}
		n := notify.Note{Title: "Usage limit reached", Tag: "hourglass",
			Body: fmt.Sprintf("%s paused until %s.", strings.Join(names, ", "), until.Local().Format("Mon 15:04"))}
		if len(paused) == 1 {
			n.Link = link("/m/" + string(paused[0].ID))
		}
		out = append(out, n)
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

// coreWait is how long an agent's question waits before it alerts you when
// Core watches the crew live and may answer it itself.
const coreWait = 45 * time.Second

// focusFresh is how long a "the window is in front" report from the app lasts.
const focusFresh = 12 * time.Second

type heldNote struct {
	note      notify.Note
	attention string
	due       time.Time
}

// alert sends what changed since the last look. While the Orbyte window is
// in front of you, nothing is sent: you see it there. With live crew
// updates, an agent's question first waits a little for Core to answer it.
func (s *Server) alert(ctx context.Context, sessions []domain.Session) {
	if s.Notifier == nil {
		return
	}
	plans, _ := s.Sessions.Store.ListPlans(ctx)
	now := time.Now()
	byID := map[string]domain.Session{}
	for _, x := range sessions {
		byID[string(x.ID)] = x
	}
	var send []notify.Note
	for _, n := range s.alerts.notes(sessions, plans, s.phoneLink) {
		if x, ok := byID[n.About]; ok && n.Tag == "raising_hand" && s.coreLive() && x.Role != domain.RoleCore && x.Asking == nil {
			s.held.Store(n.About, heldNote{note: n, attention: x.Attention, due: now.Add(coreWait)})
			continue
		}
		send = append(send, n)
	}
	s.held.Range(func(k, v any) bool {
		h := v.(heldNote)
		x, ok := byID[k.(string)]
		switch {
		case !ok || x.Status() != domain.StatusNeedsInput || x.Attention != h.attention:
			s.held.Delete(k) // answered meanwhile (by Core, or by you)
		case now.After(h.due):
			s.held.Delete(k)
			send = append(send, h.note)
		}
		return true
	})
	if len(send) > 0 && s.focused(now) {
		s.Log.Debug("alerts not sent: the Orbyte window is in front", "count", len(send))
		return
	}
	for _, n := range send {
		s.Notifier.Send(ctx, n)
	}
}

// focused reports whether the app said recently that its window is in front.
func (s *Server) focused(now time.Time) bool {
	t, _ := s.uiFocus.Load().(time.Time)
	return !t.IsZero() && now.Sub(t) < focusFresh
}

// phoneLink is a link into the phone app for a path, or "" without one.
func (s *Server) phoneLink(path string) string {
	base := s.phoneURL()
	if base == "" {
		return ""
	}
	return base + path
}

// focusRoutes: the app says while its window is in front (every few seconds)
// and when it goes to the back.
func (s *Server) focusRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/ui/focus", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Focused bool `json:"focused"`
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if req.Focused {
			s.uiFocus.Store(time.Now())
		} else {
			s.uiFocus.Store(time.Time{})
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
