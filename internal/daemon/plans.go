package daemon

import (
	"errors"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/planner"
	"github.com/yashsrivastavv/orbyte/internal/repos"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// RepoDTO is a known checkout; Match marks a checkout of the asked ticket's repository.
type RepoDTO struct {
	repos.Local
	Match bool `json:"match,omitempty"`
}

// ReposResponse answers GET /api/v1/repos.
type ReposResponse struct {
	Repos  []RepoDTO `json:"repos"`
	Wanted []string  `json:"wanted"`
}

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
			Force               bool
			Images              []string // names from POST /api/v1/images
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
		images, err := s.DraftImages(req.Images)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
			return
		}
		sr := planner.StartRequest{RepoPath: req.Repo, Ticket: strings.TrimSpace(req.Prompt), Skip: skip, Force: req.Force, Images: images}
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
	// The checkouts Orbyte knows, for the repository picker. With ?issue=KEY
	// it also lists the repositories that ticket links to and marks the
	// checkouts of them.
	// Clone a repository you don't have yet. An existing checkout of the same
	// repository (yours or an earlier clone) is used instead of a new one.
	mux.HandleFunc("POST /api/v1/repos/clone", func(w http.ResponseWriter, r *http.Request) {
		if !need(w) {
			return
		}
		var req struct {
			URL string `json:"url"`
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		url, dir, err := workspace.CloneTarget(req.URL, s.Plans.CloneRoot(), s.cloneScheme(req.URL))
		if err != nil {
			writeErr(w, err)
			return
		}
		if want, err := scm.ParseRemote(url); err == nil {
			for _, l := range s.Plans.KnownRepos(r.Context()) {
				if got, err := scm.ParseRemote(workspace.RemoteURL(r.Context(), l.Path)); err == nil && repos.Same(got, want) {
					writeJSON(w, 200, map[string]any{"repo": l, "cloned": false})
					return
				}
			}
		}
		_, statErr := os.Stat(filepath.Join(dir, ".git"))
		if err := workspace.Clone(r.Context(), url, dir); err != nil {
			writeErr(w, err)
			return
		}
		// The repository list gives real paths (on macOS /var is /private/var);
		// give the clone's the same way, so the page finds it in the list.
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		writeJSON(w, 200, map[string]any{"repo": repos.Identify(r.Context(), dir), "cloned": statErr != nil})
	})
	mux.HandleFunc("GET /api/v1/repos", func(w http.ResponseWriter, r *http.Request) {
		if !need(w) {
			return
		}
		out := ReposResponse{Repos: []RepoDTO{}, Wanted: []string{}}
		known := s.Plans.KnownRepos(r.Context())
		var wanted []scm.Repo
		if key := strings.TrimSpace(r.URL.Query().Get("issue")); key != "" {
			if t, err := s.tracker(); err == nil {
				if issue, err := t.Get(r.Context(), key); err == nil {
					wanted = repos.Mentioned(issue.TaskPrompt(""), s.Plans.CodeHosts()...)
				}
			}
		}
		match := map[string]bool{}
		for _, l := range repos.Matching(known, wanted) {
			match[l.Path] = true
		}
		for _, l := range known {
			out.Repos = append(out.Repos, RepoDTO{Local: l, Match: match[l.Path]})
		}
		for _, w := range wanted {
			out.Wanted = append(out.Wanted, w.String())
		}
		writeJSON(w, 200, out)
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

// cloneScheme is http for your GitLab when its address is http (as some
// company GitLabs are), else https: used when the address has no scheme.
func (s *Server) cloneScheme(raw string) string {
	gl := os.Getenv("ORBYTE_GITLAB_URL")
	if gl == "" && s.Sessions.Settings != nil {
		gl = s.Sessions.Settings.File().GitLabURL
	}
	if u, err := neturl.Parse(gl); err == nil && u.Scheme == "http" && u.Host != "" &&
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), strings.ToLower(u.Host)+"/") {
		return "http"
	}
	return "https"
}
