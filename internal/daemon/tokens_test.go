package daemon_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/secrets"
)

func TestSaveTokenChecksItFirst(t *testing.T) {
	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v4/user" || r.Header.Get("PRIVATE-TOKEN") != "glpat-good" {
			http.Error(w, "401", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"username":"yash"}`))
	}))
	defer gl.Close()
	file := filepath.Join(t.TempDir(), "secrets.json")
	sec := &secrets.Store{File: file, Keychain: secrets.NoKeychain}
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Secrets: sec}
	srv.Connections.GitLab.URL = gl.URL
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	put := func(name, tok string) map[string]any {
		req, _ := http.NewRequest("PUT", ts.URL+"/api/v1/settings/tokens/"+name, strings.NewReader(`{"token":`+mustJSON(tok)+`}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return out
	}

	r := put("gitlab", "glpat-wrong")
	if r["ok"] != false || !strings.Contains(r["error"].(string), "wrong or has expired") {
		t.Fatalf("a wrong token should be refused: %v", r)
	}
	if v, _ := sec.Get(context.Background(), "gitlab"); v != "" {
		t.Fatal("a refused token was saved")
	}
	r = put("gitlab", " glpat-good\n")
	if r["ok"] != true || r["user"] != "yash" || !strings.Contains(r["where"].(string), "only you can read it") {
		t.Fatalf("good token: %v", r)
	}
	if v, _ := sec.Get(context.Background(), "gitlab"); v != "glpat-good" {
		t.Fatalf("saved %q", v)
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Fatalf("mode %v", fi.Mode())
	}
	// The token never comes back out.
	resp, _ := ts.Client().Get(ts.URL + "/api/v1/settings")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(b), "glpat-good") {
		t.Fatal("the settings API returned the token")
	}
	if r := put("aws", "x"); r["ok"] == true {
		t.Fatal("unknown service accepted")
	}

	req, _ := http.NewRequest("DELETE", ts.URL+"/api/v1/settings/tokens/gitlab", nil)
	if resp, err := ts.Client().Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("delete %v %v", resp, err)
	}
	if v, _ := sec.Get(context.Background(), "gitlab"); v != "" {
		t.Fatal("still saved after remove")
	}
}

func mustJSON(s string) string { b, _ := json.Marshal(s); return string(b) }
