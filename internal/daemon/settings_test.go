package daemon_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/settings"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

func TestSettingsAPI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the repository paths in it are Unix ones")
	}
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

func TestJiraConnectionTest(t *testing.T) {
	ok := false
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok {
			w.WriteHeader(401)
			io.WriteString(w, `{"errorMessages":["unauthorized"]}`)
			return
		}
		io.WriteString(w, `{"displayName":"Yash Srivastava"}`)
	}))
	defer jiraSrv.Close()
	dir := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(dir, "s.json"))
	prefs, _ := settings.Open(filepath.Join(dir, "settings.json"))
	prefs.WithEnv(func(string) (string, bool) { return "", false })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}, Settings: prefs}, JiraToken: "t"}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	try := func() map[string]any {
		req, _ := http.NewRequest("POST", ts.URL+"/api/v1/settings/jira/test", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		res, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return out
	}
	if out := try(); out["ok"] != false || !strings.Contains(out["error"].(string), "site, an email") {
		t.Fatalf("missing details: %v", out)
	}
	_ = prefs.Save(settings.File{Jira: settings.Jira{URL: jiraSrv.URL, Email: "yash@acme.io"}})
	if out := try(); out["ok"] != false || !strings.Contains(out["error"].(string), "rejected the email and token") {
		t.Fatalf("401: %v", out)
	}
	ok = true
	if out := try(); out["ok"] != true || out["user"] != "Yash Srivastava" {
		t.Fatalf("ok: %v", out)
	}
}
