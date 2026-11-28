package daemon_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/settings"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

func TestSettingsAPI(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(dir, "s.json"))
	prefs, _ := settings.Open(filepath.Join(dir, "settings.json"))
	prefs.WithEnv(func(k string) (string, bool) {
		if k == "ORBYTE_GITLAB_URL" {
			return "https://gitlab.acme.io", true
		}
		return "", false
	})
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions:    session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}, Settings: prefs},
		StartedWith: daemon.SettingsSnapshot(prefs)}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	put := func(body string) (int, map[string]any) {
		req, _ := http.NewRequest("PUT", ts.URL+"/api/v1/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	if code, out := put(`{"maxAgents": -3}`); code != 400 || !strings.Contains(out["error"].(string), "between 0") {
		t.Fatalf("bad limit accepted: %d %v", code, out)
	}
	code, out := put(`{"maxAgents": 2, "models": {"review": "haiku", "dev": ""}, "jira": {"url": "https://acme.atlassian.net"}, "repos": {"/code/pay": {"skipQA": true}, "/code/x": {}}}`)
	if code != 200 {
		t.Fatalf("save: %d %v", code, out)
	}
	eff := out["effective"].(map[string]any)
	if eff["maxAgents"].(float64) != 2 || eff["models"].(map[string]any)["review"] != "haiku" {
		t.Fatalf("effective %v", eff)
	}
	if out["shell"].(map[string]any)["gitlabUrl"] != "ORBYTE_GITLAB_URL" {
		t.Fatalf("shell lock missing: %v", out["shell"])
	}
	if r := out["restart"].([]any); len(r) != 1 || r[0] != "jira.url" {
		t.Fatalf("restart %v", r)
	}
	if repos := out["file"].(map[string]any)["repos"].(map[string]any); len(repos) != 1 {
		t.Fatalf("empty repo settings should be dropped: %v", repos)
	}
	if prefs.MaxAgents() != 2 || !prefs.Repo("/code/pay").SkipQA {
		t.Fatal("not applied live")
	}
}
