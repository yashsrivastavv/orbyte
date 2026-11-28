package daemon

import (
	"net/http"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/yashsrivastavv/orbyte/internal/config"
	"github.com/yashsrivastavv/orbyte/internal/settings"
)

// Connections is what the daemon found at startup for each outside service.
// Tokens themselves are never sent to the page.
type Connections struct {
	GitHub struct {
		Connected bool   `json:"connected"`
		From      string `json:"from,omitempty"` // "gh auth token" or "environment"
		API       string `json:"api"`
	} `json:"github"`
	GitLab struct {
		Connected bool   `json:"connected"`
		URL       string `json:"url"`
	} `json:"gitlab"`
	Jira struct {
		Connected bool   `json:"connected"`
		Site      string `json:"site,omitempty"`
		TokenSet  bool   `json:"tokenSet"`
		Error     string `json:"error,omitempty"`
	} `json:"jira"`
	Claude struct {
		Command string `json:"command"`
		Found   bool   `json:"found"`
	} `json:"claude"`
}

// RestartKeys are settings read once when the daemon starts.
var RestartKeys = []string{"jira.url", "jira.email", "jira.jql", "jira.startStatus", "gitlabUrl", "githubApiUrl", "coreAutostart"}

// SettingsSnapshot records the restart-only values the daemon started with.
func SettingsSnapshot(st *settings.Store) map[string]string {
	out := map[string]string{}
	for _, k := range RestartKeys {
		if k == "coreAutostart" {
			out[k] = strconv.FormatBool(st.CoreAutostart())
			continue
		}
		out[k] = st.Value(k, "")
	}
	return out
}

type settingsView struct {
	File      settings.File     `json:"file"`
	Effective map[string]any    `json:"effective"`
	Shell     map[string]string `json:"shell"` // setting -> the shell variable that sets it
	Defaults  map[string]any    `json:"defaults"`
	Repos     []string          `json:"repos"`
	// Restart lists saved settings that take effect when ORBYTE restarts.
	Restart     []string    `json:"restart"`
	Connections Connections `json:"connections"`
}

func (s *Server) settingsView(r *http.Request) settingsView {
	st := s.Sessions.Settings
	v := settingsView{File: st.File(), Shell: map[string]string{}, Connections: s.Connections,
		Defaults: map[string]any{"maxAgents": settings.DefaultMaxAgents, "jira.jql": config.DefaultJQL}}
	for k := range settings.Env {
		if name, ok := st.FromShell(k); ok {
			v.Shell[k] = name
		}
	}
	models := map[string]string{}
	for _, role := range settings.Roles {
		models[role] = st.Model(role)
	}
	v.Effective = map[string]any{
		"maxAgents": st.MaxAgents(), "models": models, "autoReview": st.AutoReview(), "coreAutostart": st.CoreAutostart(),
		"jira.url": st.Value("jira.url", ""), "jira.email": st.Value("jira.email", ""),
		"jira.jql": st.Value("jira.jql", config.DefaultJQL), "jira.startStatus": st.Value("jira.startStatus", ""),
		"gitlabUrl": st.Value("gitlabUrl", ""), "githubApiUrl": st.Value("githubApiUrl", ""),
	}
	now := SettingsSnapshot(st)
	for _, k := range RestartKeys {
		if s.StartedWith != nil && now[k] != s.StartedWith[k] {
			v.Restart = append(v.Restart, k)
		}
	}
	// Repositories ORBYTE knows: those of agents and plans, and any with settings.
	seen := map[string]bool{}
	for p := range v.File.Repos {
		seen[p] = true
	}
	if all, err := s.Sessions.Store.List(r.Context()); err == nil {
		for _, x := range all {
			if x.RepoPath != "" && !x.Resident {
				seen[filepath.Clean(x.RepoPath)] = true
			}
		}
	}
	if plans, err := s.Sessions.Store.ListPlans(r.Context()); err == nil {
		for _, p := range plans {
			if p.RepoPath != "" {
				seen[filepath.Clean(p.RepoPath)] = true
			}
		}
	}
	for p := range seen {
		v.Repos = append(v.Repos, p)
	}
	sort.Strings(v.Repos)
	return v
}

func (s *Server) settingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/settings", func(w http.ResponseWriter, r *http.Request) {
		if s.Sessions.Settings == nil {
			writeJSON(w, http.StatusNotFound, errorBody{Error: "settings are not available"})
			return
		}
		writeJSON(w, 200, s.settingsView(r))
	})
	mux.HandleFunc("PUT /api/v1/settings", func(w http.ResponseWriter, r *http.Request) {
		st := s.Sessions.Settings
		if st == nil {
			writeJSON(w, http.StatusNotFound, errorBody{Error: "settings are not available"})
			return
		}
		var f settings.File
		if err := decode(r, &f); err != nil {
			writeErr(w, err)
			return
		}
		clean := map[string]settings.Repo{}
		for p, rp := range f.Repos {
			if rp != (settings.Repo{}) {
				clean[filepath.Clean(p)] = rp
			}
		}
		f.Repos = clean
		for role, m := range f.Models {
			if m == "" {
				delete(f.Models, role)
			}
		}
		if err := st.Save(f); err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
			return
		}
		s.Log.Info("settings saved")
		writeJSON(w, 200, s.settingsView(r))
	})
}
