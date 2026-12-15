package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/secrets"
	"github.com/yashsrivastavv/orbyte/internal/tracker/jira"
)

// Tokens are set from Settings: Orbyte tries the token against its service
// first, so a wrong or expired one is caught before anything is saved, then
// keeps it in the system keychain. The daemon restarts to use it (agents
// keep running). A token never comes back out through the API.
func (s *Server) tokenRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/v1/settings/tokens/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if s.Secrets == nil || !secrets.Known(name) {
			writeJSON(w, http.StatusNotFound, errorBody{Error: "no such token"})
			return
		}
		var req struct {
			Token string `json:"token"`
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		tok := strings.TrimSpace(req.Token)
		if tok == "" {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "Paste a token first."})
			return
		}
		who, err := s.tryToken(r.Context(), name, tok)
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		where, err := s.Secrets.Set(r.Context(), name, tok)
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "Could not save it: " + err.Error()})
			return
		}
		s.Log.Info("token saved", "service", name, "user", who, "in", where)
		writeJSON(w, 200, map[string]any{"ok": true, "user": who, "where": where})
	})
	mux.HandleFunc("DELETE /api/v1/settings/tokens/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if s.Secrets == nil || !secrets.Known(name) {
			writeJSON(w, http.StatusNotFound, errorBody{Error: "no such token"})
			return
		}
		if err := s.Secrets.Delete(r.Context(), name); err != nil {
			writeErr(w, err)
			return
		}
		s.Log.Info("token removed", "service", name)
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}

// tryToken signs in to the service with tok and says as whom.
func (s *Server) tryToken(ctx context.Context, name, tok string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	switch name {
	case secrets.GitHub:
		api := strings.TrimRight(s.Connections.GitHub.API, "/")
		if api == "" {
			api = "https://api.github.com"
		}
		var u struct {
			Login string `json:"login"`
		}
		err := getJSON(ctx, api+"/user", map[string]string{"Authorization": "Bearer " + tok, "Accept": "application/vnd.github+json"}, &u)
		if err != nil {
			return "", fmt.Errorf("GitHub (%s) did not accept it: %v", hostOf(api), err)
		}
		return u.Login, nil
	case secrets.GitLab:
		base := strings.TrimRight(s.Connections.GitLab.URL, "/")
		if base == "" {
			base = "https://gitlab.com"
		}
		var u struct {
			Username string `json:"username"`
		}
		if err := getJSON(ctx, base+"/api/v4/user", map[string]string{"PRIVATE-TOKEN": tok}, &u); err != nil {
			return "", fmt.Errorf("GitLab (%s) did not accept it: %v. Check the GitLab address above, and that the token has the api scope", hostOf(base), err)
		}
		return u.Username, nil
	case secrets.Jira:
		st := s.Sessions.Settings
		site, email := s.Connections.Jira.Site, ""
		if st != nil {
			site, email = st.Value("jira.url", site), st.Value("jira.email", "")
		}
		if site == "" || email == "" {
			return "", fmt.Errorf("Fill in the Jira site and email first: a Jira API token works with the email it belongs to")
		}
		c, err := jira.New(jira.Config{BaseURL: site, Email: email, Token: tok}, nil)
		if err != nil {
			return "", fmt.Errorf("%s", jiraHint(err))
		}
		who, err := c.Myself(ctx)
		if err != nil {
			return "", fmt.Errorf("%s", jiraHint(err))
		}
		return who, nil
	}
	return "", fmt.Errorf("no such token")
}

func getJSON(ctx context.Context, url string, headers map[string]string, v any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	for k, x := range headers {
		req.Header.Set(k, x)
	}
	req.Header.Set("User-Agent", "orbyte")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 401:
		return fmt.Errorf("the token is wrong or has expired (401)")
	case resp.StatusCode == 403:
		return fmt.Errorf("the token is missing a permission (403)")
	case resp.StatusCode != 200:
		return fmt.Errorf("%s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func hostOf(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	h, _, _ := strings.Cut(u, "/")
	return h
}
