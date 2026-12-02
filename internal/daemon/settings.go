package daemon

import (
	"errors"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/yashsrivastavv/orbyte/internal/config"
	"github.com/yashsrivastavv/orbyte/internal/settings"
	"github.com/yashsrivastavv/orbyte/internal/tracker/jira"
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
		// Missing lists what Jira still needs (site, email, token), from the
		// values in force now, so a fix shows before a restart.
		Missing []string `json:"missing,omitempty"`
	} `json:"jira"`
	Claude struct {
		Command string `json:"command"`
		Found   bool   `json:"found"`
	} `json:"claude"`
	Codex struct {
		Command string `json:"command"`
		Found   bool   `json:"found"`
	} `json:"codex"`
}

// RestartKeys are settings read once when the daemon starts.
var RestartKeys = []string{"jira.url", "jira.email", "jira.jql", "gitlabUrl", "githubApiUrl", "coreAutostart"}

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
	// Restart lists saved settings that take effect when Orbyte restarts.
	Restart     []string    `json:"restart"`
	Connections Connections `json:"connections"`
}

func (s *Server) settingsView(r *http.Request) settingsView {
	st := s.Sessions.Settings
	conns := s.Connections
	conns.Jira.Missing = nil
	if st.Value("jira.url", "") == "" {
		conns.Jira.Missing = append(conns.Jira.Missing, "site")
	}
	if st.Value("jira.email", "") == "" {
		conns.Jira.Missing = append(conns.Jira.Missing, "email")
	}
	if !conns.Jira.TokenSet {
		conns.Jira.Missing = append(conns.Jira.Missing, "token")
	}
	v := settingsView{File: st.File(), Shell: map[string]string{}, Connections: conns,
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
	agents := map[string]string{}
	for _, role := range []string{"dev", "qa", "review"} {
		agents[role] = st.Agent(role)
	}
	v.Effective = map[string]any{
		"agents": agents, "codexModel": st.CodexModel(), "permissionMode": st.PermissionMode(),
		"maxAgents": st.MaxAgents(), "models": models, "autoReview": st.AutoReview(), "coreAutostart": st.CoreAutostart(), "coreLive": st.CoreLive(), "signOff": st.SignOff(), "updateCheck": st.UpdateCheck(),
		"jira.url": st.Value("jira.url", ""), "jira.email": st.Value("jira.email", ""),
		"jira.jql": st.Value("jira.jql", config.DefaultJQL), "jira.startStatus": st.Value("jira.startStatus", ""),
		"gitlabUrl": st.Value("gitlabUrl", ""), "githubApiUrl": st.Value("githubApiUrl", ""),
		"jira.autoPlan": st.JiraAutoPlan(), "notify.desktop": st.NotifyDesktop(),
		"jira.sync": st.JiraSync(), "jira.reviewStatus": st.Value("jira.reviewStatus", ""), "jira.doneStatus": st.Value("jira.doneStatus", ""),
		"notify.ntfy": s.Notifier != nil && s.Notifier.NtfyURL != "", "remote.addr": st.Value("remote.addr", ""), "remote.url": st.Value("remote.url", ""),
	}
	now := SettingsSnapshot(st)
	for _, k := range RestartKeys {
		if s.StartedWith != nil && now[k] != s.StartedWith[k] {
			v.Restart = append(v.Restart, k)
		}
	}
	// Repositories Orbyte knows: those of agents and plans, and any with settings.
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
	// Test the Jira site and email in force now (saved or from the shell)
	// with the token the daemon has, without a restart.
	mux.HandleFunc("POST /api/v1/settings/jira/test", func(w http.ResponseWriter, r *http.Request) {
		st := s.Sessions.Settings
		if st == nil {
			writeJSON(w, http.StatusNotFound, errorBody{Error: "settings are not available"})
			return
		}
		c, err := jira.New(jira.Config{BaseURL: st.Value("jira.url", ""), Email: st.Value("jira.email", ""), Token: s.JiraToken}, nil)
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": jiraHint(err)})
			return
		}
		who, err := c.Myself(r.Context())
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": jiraHint(err)})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "user": who})
	})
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
		for role, a := range f.Agents {
			if a == "" || a == "claude" {
				delete(f.Agents, role)
			}
		}
		if err := st.Save(f); err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
			return
		}
		s.ApplyPhoneSettings()
		s.Log.Info("settings saved")
		writeJSON(w, 200, s.settingsView(r))
	})
}

// jiraHint turns a Jira failure into what to change.
func jiraHint(err error) string {
	var ae *jira.APIError
	switch {
	case errors.Is(err, jira.ErrNotConfigured):
		return "Jira needs a site, an email and an API token."
	case errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403):
		return "Jira rejected the email and token (" + strconv.Itoa(ae.Status) + "). Check that the email is the one the API token was created with, and that the token is current."
	case errors.As(err, &ae) && ae.Status == 404:
		return "Nothing found at that site (404). Use your Atlassian address, like https://yourco.atlassian.net."
	}
	return err.Error()
}
