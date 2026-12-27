package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.3.2", "0.3.1", true}, {"0.3.10", "0.3.9", true}, {"1.0.0", "0.99.99", true},
		{"0.3.1", "0.3.1", false}, {"0.3.0", "0.3.1", false}, {"v0.4.0", "0.3.9", true},
		{"0.3.2", "0.0.1-dev", true}, {"0.3.2-rc1", "0.3.1", true}, {"garbage", "0.1.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestDetectSourceBuild(t *testing.T) {
	if m, _ := Detect("/home/me/orbyte/orbyte", "0.0.1-dev"); m != MethodSource {
		t.Fatalf("dev build: %s", m)
	}
	if m, _ := Detect("/home/me/orbyte/orbyte", "0.3.3+dirty"); m != MethodSource {
		t.Fatalf("build with local changes: %s", m)
	}
	if m, _ := Detect("/home/me/orbyte/orbyte", "dev+9c1688e"); m != MethodSource {
		t.Fatalf("build from a commit: %s", m)
	}
	if m, _ := Detect("/home/me/bin/orbyte", "0.3.1"); m != MethodBinary {
		t.Fatalf("plain binary: %s", m)
	}
}

// fakeRelease serves a GitHub-style release with the given files.
func fakeRelease(t *testing.T, version string, files map[string][]byte, badSum string) *httptest.Server {
	t.Helper()
	var sums strings.Builder
	for name, body := range files {
		h := sha256.Sum256(body)
		sum := hex.EncodeToString(h[:])
		if name == badSum {
			sum = strings.Repeat("0", 64)
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, name)
	}
	files["SHA256SUMS"] = []byte(sums.String())
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/"+Repo+"/releases/latest" {
			var assets []string
			for name := range files {
				assets = append(assets, fmt.Sprintf(`{"name":%q,"browser_download_url":%q}`, name, srv.URL+"/dl/"+name))
			}
			fmt.Fprintf(w, `{"tag_name":"v%s","body":"Notes","html_url":"https://example/rel","published_at":"2026-12-01T10:00:00Z","assets":[%s]}`,
				version, strings.Join(assets, ","))
			return
		}
		if b, ok := files[strings.TrimPrefix(r.URL.Path, "/dl/")]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func tarball(t *testing.T, dir string, bin []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string][]byte{dir + "/README.md": []byte("hi"), dir + "/orbyte": bin} {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write(body)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestDownloadChecksAndExtract(t *testing.T) {
	name := Asset(MethodBinary, "0.3.2")
	bin := []byte("#!/bin/sh\necho new\n")
	srv := fakeRelease(t, "0.3.2", map[string][]byte{name: tarball(t, "orbyte_0.3.2", bin), "other.deb": []byte("x")}, "other.deb")
	c := Checker{API: srv.URL}
	rel, err := c.Latest(context.Background())
	if err != nil || rel.Version != "0.3.2" || rel.Notes != "Notes" {
		t.Fatalf("latest: %+v %v", rel, err)
	}
	dir := t.TempDir()
	got, err := c.Download(context.Background(), rel, name, dir)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "orbyte")
	os.WriteFile(exe, []byte("old"), 0o755)
	newBin, err := ExtractBinary(got, exe)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(newBin); !bytes.Equal(b, bin) {
		t.Fatalf("extracted %q", b)
	}
	// A file that does not match SHA256SUMS is refused and not kept.
	if _, err := c.Download(context.Background(), rel, "other.deb", dir); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("bad checksum accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "other.deb")); err == nil {
		t.Fatal("kept a file that failed its checksum")
	}
	if _, err := c.Download(context.Background(), rel, "missing.dmg", dir); err == nil {
		t.Fatal("downloaded an asset the release does not have")
	}
}

func TestRefusesOtherHosts(t *testing.T) {
	err := Checker{}.get(context.Background(), "http://evil.example/x", nil)
	if err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("got %v", err)
	}
}

func TestSwapBinary(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "orbyte")
	os.WriteFile(exe, []byte("old"), 0o755)
	os.WriteFile(exe+".new", []byte("new"), 0o755)
	if err := SwapBinary(exe); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Fatalf("got %q", b)
	}
}

func TestSwapApp(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "Orbyte.app")
	os.MkdirAll(filepath.Join(app, "Contents"), 0o755)
	os.WriteFile(filepath.Join(app, "Contents", "v"), []byte("old"), 0o644)
	staged := filepath.Join(dir, ".Orbyte-update.app")
	os.MkdirAll(filepath.Join(staged, "Contents"), 0o755)
	os.WriteFile(filepath.Join(staged, "Contents", "v"), []byte("new"), 0o644)
	if err := SwapApp(app); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(app, "Contents", "v")); string(b) != "new" {
		t.Fatalf("got %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".Orbyte-old.app")); err == nil {
		t.Fatal("old app left behind")
	}
}

func TestInstallDebUsesDpkgFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dpkg is for Linux")
	}
	oldMissing := missingRecommends
	missingRecommends = func(context.Context, string) []string { return nil }
	defer func() { missingRecommends = oldMissing }()
	if _, err := exec.LookPath("pkexec"); err != nil {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "pkexec"), []byte("#!/bin/sh\n"), 0o755)
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	old := privileged
	defer func() { privileged = old }()
	var calls []string
	fail := map[string]bool{}
	privileged = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if fail[args[0]] {
			return []byte("dpkg: dependency problems prevent configuration of orbyte"), exec.Command("false").Run()
		}
		return nil, nil
	}
	if err := InstallDeb(context.Background(), "/tmp/o.deb"); err != nil || len(calls) != 1 || calls[0] != "/usr/bin/dpkg -i /tmp/o.deb" {
		t.Fatalf("dpkg path: %v %q", err, calls)
	}
	calls = nil
	fail["/usr/bin/dpkg"] = true
	if err := InstallDeb(context.Background(), "/tmp/o.deb"); err != nil || len(calls) != 2 || !strings.HasPrefix(calls[1], "/usr/bin/apt-get install -y") {
		t.Fatalf("apt fallback: %v %q", err, calls)
	}
	// A recommended package is missing (libsecret-tools): straight to apt,
	// which installs it too, with one password prompt.
	missingRecommends = func(context.Context, string) []string { return []string{"libsecret-tools"} }
	calls, fail = nil, map[string]bool{}
	if err := InstallDeb(context.Background(), "/tmp/o.deb"); err != nil || len(calls) != 1 || !strings.HasPrefix(calls[0], "/usr/bin/apt-get install -y") {
		t.Fatalf("missing recommends: %v %q", err, calls)
	}
}

// When GitHub's API refuses (60 requests an hour per network without
// signing in), the newest release is found from github.com's own pages: the
// releases/latest redirect for the tag, its SHA256SUMS for the files. The
// result downloads and checks like any other.
func TestLatestWhenTheAPIIsRateLimited(t *testing.T) {
	name := Asset(MethodBinary, "0.5.9")
	bin := []byte("#!/bin/sh\necho new\n")
	tgz := tarball(t, "orbyte_0.5.9", bin)
	h := sha256.Sum256(tgz)
	sums := hex.EncodeToString(h[:]) + "  " + name + "\n" + strings.Repeat("1", 64) + " *orbyte_0.5.9_amd64.deb\n"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		http.Error(w, `{"message":"API rate limit exceeded"}`, 403)
	}))
	defer api.Close()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/" + Repo + "/releases"
		switch r.URL.Path {
		case base + "/latest":
			http.Redirect(w, r, base+"/tag/v0.5.9", http.StatusFound)
		case base + "/download/v0.5.9/SHA256SUMS":
			w.Write([]byte(sums))
		case base + "/download/v0.5.9/" + name:
			w.Write(tgz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer web.Close()

	c := Checker{API: api.URL, Web: web.URL}
	rel, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != "0.5.9" || rel.Tag != "v0.5.9" || !strings.HasSuffix(rel.URL, "/releases/tag/v0.5.9") {
		t.Fatalf("release %+v", rel)
	}
	if _, ok := rel.Assets["orbyte_0.5.9_amd64.deb"]; !ok || len(rel.Assets) != 3 {
		t.Fatalf("assets %v", rel.Assets)
	}
	got, err := c.Download(context.Background(), rel, name, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(got); !bytes.Equal(b, tgz) {
		t.Fatal("downloaded file differs")
	}

	// Both refusing: say what happened, plainly.
	web.Close()
	if _, err := c.Latest(context.Background()); err == nil || !strings.Contains(err.Error(), "limiting requests from your network") {
		t.Fatalf("error %v", err)
	}
}
