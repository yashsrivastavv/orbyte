package daemon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/update"
)

func TestInstallUpdateReplacesBinaryThenRestarts(t *testing.T) {
	old := Version
	Version = "0.3.1"
	defer func() { Version = old }()
	dir := t.TempDir()
	exe := filepath.Join(dir, "bin", "orbyte")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("old binary"), 0o755)
	newBin := []byte("new binary")

	name := fmt.Sprintf("orbyte_0.3.2_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	var tgz bytes.Buffer
	gz := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "orbyte_0.3.2/orbyte", Mode: 0o755, Size: int64(len(newBin)), Typeflag: tar.TypeReg})
	tw.Write(newBin)
	tw.Close()
	gz.Close()
	sum := sha256.Sum256(tgz.Bytes())
	downloads := 0
	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + update.Repo + "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":"v0.3.2","body":"Faster sign-off","html_url":"https://x/rel","assets":[{"name":%q,"browser_download_url":%q},{"name":"SHA256SUMS","browser_download_url":%q}]}`,
				name, api.URL+"/dl/"+name, api.URL+"/dl/SHA256SUMS")
		case "/dl/" + name:
			downloads++
			w.Write(tgz.Bytes())
		case "/dl/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), name)
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	stopped := make(chan struct{})
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), UpdateAPI: api.URL, Exe: exe,
		UpdateDir: filepath.Join(dir, "update"), DataDir: dir, Restart: func() { close(stopped) }}
	h := s.Handler()
	get := func() UpdateView {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/update?refresh=1", nil))
		var v UpdateView
		json.Unmarshal(rec.Body.Bytes(), &v)
		return v
	}
	v := get()
	if !v.Available || !v.CanInstall || v.Latest != "0.3.2" || v.Method != "binary" || v.Notes != "Faster sign-off" {
		t.Fatalf("view: %+v", v)
	}
	// Downloading alone changes nothing: it waits for you to restart.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/update/download", strings.NewReader("{}")))
	if rec.Code != 202 {
		t.Fatalf("download: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 200 && s.updateView().State != "ready"; i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if v := s.updateView(); v.State != "ready" || !v.Ready || downloads != 1 {
		t.Fatalf("after the download: %+v (%d downloads)", v, downloads)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old binary" {
		t.Fatalf("replaced before you said so: %q", b)
	}
	// A file changed since it was checked is not installed: fetched again.
	os.WriteFile(s.upd.file, []byte("tampered"), 0o600)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/update/install", strings.NewReader("{}")))
	if rec.Code != 202 {
		t.Fatalf("install: %d %s", rec.Code, rec.Body)
	}
	select {
	case <-stopped:
	case <-time.After(20 * time.Second):
		t.Fatalf("daemon never restarted: %+v", get())
	}
	// The app saw the download arrive in full.
	if v := s.updateView(); v.Done != int64(tgz.Len()) || v.Total != int64(tgz.Len()) || v.State != "restarting" {
		t.Fatalf("progress: done %d total %d state %q, want %d", v.Done, v.Total, v.State, tgz.Len())
	}
	if b, _ := os.ReadFile(exe); !bytes.Equal(b, newBin) {
		t.Fatalf("binary not replaced: %q", b)
	}
	if r, _ := os.ReadFile(s.updateResultFile()); strings.TrimSpace(string(r)) != "ok" {
		t.Fatalf("result: %q", r)
	}
	// The next daemon reports how it went.
	s2 := &Server{Log: s.Log, UpdateDir: s.UpdateDir, Exe: exe}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s2.updateLoop(ctx)
	if s2.updateView().LastResult != "Updated to 0.3.1." { // Version is still the test's value
		t.Fatalf("last result: %q", s2.updateView().LastResult)
	}
	// It is news only just after the update.
	s2.upd.lastAt = time.Now().Add(-updatedNews - time.Second)
	if r := s2.updateView().LastResult; r != "" {
		t.Fatalf("still showing %q after the update", r)
	}
	// A failed install stays a day.
	s2.upd.lastOK, s2.upd.last = false, "The last update did not finish: x"
	if r := s2.updateView().LastResult; r == "" {
		t.Fatal("a failed install should still show")
	}
}

func TestUpdateRefusedForSourceBuild(t *testing.T) {
	old := Version
	Version = "0.0.1-dev"
	defer func() { Version = old }()
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Exe: "/home/me/orbyte/orbyte"}
	v := s.updateView()
	if v.CanInstall || v.Method != "source" || !strings.Contains(v.Why, "git pull") {
		t.Fatalf("view: %+v", v)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/update/install", strings.NewReader("{}")))
	if rec.Code != 400 {
		t.Fatalf("install on a source build: %d", rec.Code)
	}
}

func TestFailedUpdateKeepsRunning(t *testing.T) {
	old := Version
	Version = "0.3.1"
	defer func() { Version = old }()
	dir := t.TempDir()
	exe := filepath.Join(dir, "orbyte")
	os.WriteFile(exe, []byte("old"), 0o755)
	name := fmt.Sprintf("orbyte_0.3.2_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + update.Repo + "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":"v0.3.2","assets":[{"name":%q,"browser_download_url":%q},{"name":"SHA256SUMS","browser_download_url":%q}]}`,
				name, api.URL+"/dl/x", api.URL+"/dl/sums")
		case "/dl/x":
			w.Write([]byte("tampered"))
		case "/dl/sums":
			fmt.Fprintf(w, "%s  %s\n", strings.Repeat("a", 64), name)
		}
	}))
	defer api.Close()
	restarted := false
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), UpdateAPI: api.URL, Exe: exe,
		UpdateDir: filepath.Join(dir, "update"), Restart: func() { restarted = true }}
	s.checkUpdate(context.Background())
	s.installUpdate(context.Background(), *s.upd.latest)
	v := s.updateView()
	if v.State != "failed" || !strings.Contains(v.Message, "does not match") || restarted {
		t.Fatalf("view %+v restarted=%v", v, restarted)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatal("binary changed after a failed check")
	}
}

// Opening Settings looks on GitHub only when the last look is old.
func TestUpdateRefreshStale(t *testing.T) {
	hits := 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write([]byte(`{"tag_name":"v9.9.9","assets":[]}`))
	}))
	defer gh.Close()
	t.Setenv("ORBYTE_UPDATE_CHECK", "1")
	srv := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), UpdateAPI: gh.URL}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	get := func(q string) UpdateView {
		resp, err := http.Get(ts.URL + "/api/v1/update" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var v UpdateView
		json.NewDecoder(resp.Body).Decode(&v)
		return v
	}
	if v := get("?refresh=stale"); hits != 1 || v.Latest != "9.9.9" {
		t.Fatalf("first stale look: hits=%d latest=%q", hits, v.Latest)
	}
	get("?refresh=stale")
	if hits != 1 {
		t.Fatalf("a fresh look was repeated: hits=%d", hits)
	}
	get("?refresh=1")
	if hits != 2 {
		t.Fatalf("Check now did not look: hits=%d", hits)
	}
}
