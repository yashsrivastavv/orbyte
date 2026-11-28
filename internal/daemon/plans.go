package daemon

import (
	"errors"
	"net/http"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/planner"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

func (s *Server) planRoutes(mux *http.ServeMux) {
	need := func(w http.ResponseWriter) bool {
		if s.Plans == nil {
			writeErr(w, errors.New("planning is not enabled"))
			return false
		}
		return true
	}
	planErr := func(w http.ResponseWriter, err error) {
		if errors.Is(err, store.ErrPlanNotFound) {
			writeJSON(w, http.StatusNotFound, errorBody{Error: err.Error()})
			return
		}
		writeErr(w, err)
	}
	mux.HandleFunc("GET /api/v1/plans", func(w http.ResponseWriter, r *http.Request) {
		plans, err := s.Sessions.Store.ListPlans(r.Context())
		if err != nil {
			planErr(w, err)
			return
		}
		writeJSON(w, 200, plans)
	})
	mux.HandleFunc("GET /api/v1/plans/{key}", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.Sessions.Store.GetPlan(r.Context(), strings.ToUpper(r.PathValue("key")))
		if err != nil {
			planErr(w, err)
			return
		}
		writeJSON(w, 200, p)
	})
	mux.HandleFunc("POST /api/v1/plans", func(w http.ResponseWriter, r *http.Request) {
		if !need(w) {
			return
		}
		var req struct {
			Repo, Issue, Prompt string
			Skip                []string
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		skip, err := planner.ParseSkip(req.Skip)
		if err != nil {
			writeErr(w, err)
			return
		}
		sr := planner.StartRequest{RepoPath: req.Repo, Ticket: strings.TrimSpace(req.Prompt), Skip: skip}
		if key := strings.TrimSpace(req.Issue); key != "" {
			t, err := s.tracker()
			if err != nil {
				writeErr(w, err)
				return
			}
			issue, err := t.Get(r.Context(), key)
			if err != nil {
				writeErr(w, err)
				return
			}
			sr.Key, sr.Ticket = issue.Key, issue.TaskPrompt(req.Prompt)
		}
		p, err := s.Plans.Start(r.Context(), sr)
		if err != nil {
			planErr(w, err)
			return
		}
		s.Log.Info("planning started", "plan", p.Key, "core", p.Core)
		writeJSON(w, 201, p)
	})
	mux.HandleFunc("POST /api/v1/plans/submit", func(w http.ResponseWriter, r *http.Request) {
		if !need(w) {
			return
		}
		var req struct{ SessionID, Plan string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		p, err := s.Plans.Submit(r.Context(), domain.SessionID(req.SessionID), []byte(req.Plan))
		if err != nil {
			planErr(w, err)
			return
		}
		s.Log.Info("plan proposed", "plan", p.Key, "tasks", len(p.Tasks))
		writeJSON(w, 200, p)
	})
	act := func(name string, fn func(r *http.Request, key string) (domain.Plan, error)) {
		mux.HandleFunc("POST /api/v1/plans/{key}/"+name, func(w http.ResponseWriter, r *http.Request) {
			if !need(w) {
				return
			}
			p, err := fn(r, r.PathValue("key"))
			if err != nil {
				planErr(w, err)
				return
			}
			s.Log.Info("plan "+name, "plan", p.Key, "status", p.Status)
			writeJSON(w, 200, p)
		})
	}
	act("approve", func(r *http.Request, key string) (domain.Plan, error) { return s.Plans.Approve(r.Context(), key) })
	act("cancel", func(r *http.Request, key string) (domain.Plan, error) { return s.Plans.Cancel(r.Context(), key) })
	act("skip", func(r *http.Request, key string) (domain.Plan, error) {
		var req struct{ Role string }
		if err := decode(r, &req); err != nil {
			return domain.Plan{}, err
		}
		return s.Plans.SkipRole(r.Context(), key, domain.Role(strings.ToLower(req.Role)))
	})
	act("revise", func(r *http.Request, key string) (domain.Plan, error) {
		var req struct{ Feedback string }
		if err := decode(r, &req); err != nil {
			return domain.Plan{}, err
		}
		return s.Plans.Revise(r.Context(), key, req.Feedback)
	})
}
