package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/config"
	"github.com/yashsrivastavv/orbyte/internal/settings"
	"github.com/yashsrivastavv/orbyte/internal/tracker/jira"
)

// Connections is what the daemon found at startup for each outside service.
// Tokens themselves are never sent to the page.
type Connections struct {
	GitHub struct {
		Connected bool   `json:"connected"`
		From      string `json:"from,omitempty"` // "orbyte", "gh auth token" or "environment"
		API       string `json:"api"`
	} `json:"github"`
	GitLab struct {
		Connected bool   `json:"connected"`
		From      string `json:"from,omitempty"` // "orbyte" or "environment"
		URL       string `json:"url"`
	} `json:"gitlab"`
	Jira struct {
		Connected bool   `json:"connected"`
		Site      string `json:"site,omitempty"`
		TokenSet  bool   `json:"tokenSet"`
		From      string `json:"from,omitempty"` // "orbyte" or "environment"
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
	// Terminal lists the CLIs Orbyte follows from their terminal, and
	// whether each is installed here.
	Terminal []TerminalCLI `json:"terminal,omitempty"`
	// Secrets is where tokens saved in Settings are kept ("your macOS
	// Keychain"), saved or not, for the page to say.
	Secrets map[string]string `json:"secrets,omitempty"`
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
		"maxAgents": st.MaxAgents(), "models": models, "autoReview": st.AutoReview(), "coreAutostart": st.CoreAutostart(), "coreLive": st.CoreLive(), "signOff": st.SignOff(), "wrapUp": st.WrapUp(), "autoResume": st.AutoResume(), "updateCheck": st.UpdateCheck(),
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

// ConnectionIssue is a missing or broken sign-in that stops Orbyte from
// doing something for the crew right now, for the board's banner.
type ConnectionIssue struct {
	Service string   `json:"service"` // github, gitlab
	Text    string   `json:"text"`
	Repos   []string `json:"repos"`
}

// connectionIssues names code hosts the crew's repositories are on that
// Orbyte has no sign-in for (or whose sign-in was rejected).
func (s *Server) connectionIssues(ctx context.Context) []ConnectionIssue {
	all, err := s.Sessions.Store.List(ctx)
	if err != nil {
		return nil
	}
	glHost := "gitlab.com"
	if u, err := url.Parse(s.Connections.GitLab.URL); err == nil && u.Hostname() != "" {
		glHost = u.Hostname()
	}
	repos := map[string]map[string]bool{}
	rejected := map[string]string{}
	unknown := map[string]map[string]bool{} // hosts with no sign-in, by what the PR watcher saw
	for _, x := range all {
		if x.Terminated || x.Archived || x.RemoteURL == "" {
			continue
		}
		host := remoteHost(x.RemoteURL)
		if s.Observer != nil && strings.Contains(s.Observer.Watch(x.ID).Problem, "No code host login") {
			if unknown[host] == nil {
				unknown[host] = map[string]bool{}
			}
			unknown[host][filepath.Base(x.RepoPath)] = true
		}
		svc := ""
		switch {
		case host == glHost || strings.Contains(host, "gitlab"):
			svc = "gitlab"
		case host == "github.com" || strings.Contains(host, "github"):
			svc = "github"
		default:
			continue
		}
		if repos[svc] == nil {
			repos[svc] = map[string]bool{}
		}
		repos[svc][filepath.Base(x.RepoPath)] = true
		if s.Observer != nil {
			if p := s.Observer.Watch(x.ID).Problem; strings.Contains(p, "rejected") {
				rejected[svc] = p
			}
		}
	}
	// Only when no code host is connected at all: with GitHub or GitLab
	// signed in, a missing second one is not an error worth a banner.
	anyHost := s.Connections.GitHub.Connected || s.Connections.GitLab.Connected
	var out []ConnectionIssue
	add := func(svc, name string, connected bool) {
		if repos[svc] == nil {
			return
		}
		var names []string
		for r := range repos[svc] {
			names = append(names, r)
		}
		sort.Strings(names)
		kind := map[string]string{"gitlab": "merge requests", "github": "pull requests"}[svc]
		switch {
		case !connected && !anyHost:
			out = append(out, ConnectionIssue{Service: svc, Repos: names,
				Text: fmt.Sprintf("No code host is connected: Orbyte can't open or watch %s for %s. Connect %s (or GitHub).", kind, strings.Join(names, ", "), name)})
		case rejected[svc] != "":
			out = append(out, ConnectionIssue{Service: svc, Repos: names, Text: rejected[svc]})
		}
	}
	add("gitlab", "GitLab", s.Connections.GitLab.Connected)
	add("github", "GitHub", s.Connections.GitHub.Connected)
	if len(out) == 0 && !anyHost {
		// A host Orbyte could not place (a self-hosted GitLab under another
		// name): still say which one has no sign-in.
		var hosts []string
		for h := range unknown {
			hosts = append(hosts, h)
		}
		sort.Strings(hosts)
		for _, h := range hosts {
			var names []string
			for r := range unknown[h] {
				names = append(names, r)
			}
			sort.Strings(names)
			svc := "gitlab"
			if strings.Contains(h, "github") {
				svc = "github"
			}
			out = append(out, ConnectionIssue{Service: svc, Repos: names,
				Text: fmt.Sprintf("No code host is connected: no sign-in for %s, so Orbyte can't open or watch pull requests for %s. For a self-hosted GitLab, set its address and a token.", h, strings.Join(names, ", "))})
		}
	}
	return out
}

// remoteHost is the host of a git remote: https://host/... or git@host:...
func remoteHost(remote string) string {
	r := strings.TrimSpace(remote)
	if u, err := url.Parse(r); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	if at := strings.Index(r, "@"); at >= 0 {
		r = r[at+1:]
	}
	if i := strings.IndexAny(r, ":/"); i >= 0 {
		r = r[:i]
	}
	return strings.ToLower(r)
}

// TerminalCLI is one terminal-followed coding agent, for Settings.
type TerminalCLI struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Found   bool   `json:"found"`
	Install string `json:"install"`
	Needs   string `json:"needs"`
}
