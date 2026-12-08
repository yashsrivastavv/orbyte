package daemon

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
)

// Commands agents may run without asking (Settings › Agents): Orbyte's own,
// and per repository the ones you approved with "Allow always".

type approvalRepo struct {
	Repo  string   `json:"repo"`
	Name  string   `json:"name"`
	Rules []string `json:"rules"`
}

func (s *Server) approvalRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/approvals", func(w http.ResponseWriter, r *http.Request) {
		repos := []approvalRepo{}
		for repo, rules := range s.Sessions.Approvals() {
			repos = append(repos, approvalRepo{Repo: repo, Name: filepath.Base(repo), Rules: rules})
		}
		writeJSON(w, 200, map[string]any{"orbyte": claudecode.OrbyteAllowed, "repos": repos})
	})
	mux.HandleFunc("POST /api/v1/approvals/remove", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Repo string `json:"repo"`
			Rule string `json:"rule"`
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if strings.TrimSpace(req.Repo) == "" || strings.TrimSpace(req.Rule) == "" {
			writeErr(w, errors.New("repo and rule are required"))
			return
		}
		if err := s.Sessions.RemoveApproval(r.Context(), req.Repo, req.Rule); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
