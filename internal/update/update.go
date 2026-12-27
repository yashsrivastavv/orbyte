// Package update keeps Orbyte up to date from inside the app.
//
// It reads the latest GitHub release, picks the file for how this copy was
// installed, checks it against the release's SHA256SUMS, and installs it:
//
//   - macOS app (Orbyte.app, with orbyte inside): Orbyte.dmg; the new app
//     replaces the old one (its window code takes effect the next time the
//     app opens).
//   - Debian/Ubuntu package (/usr/bin/orbyte from the .deb): the new .deb,
//     installed with pkexec, which shows the system's password dialog.
//   - A plain binary (from a .tar.gz): the binary is replaced in place.
//
// The daemon keeps running while the new version is put in place, then
// restarts into it; if anything fails (or the password dialog is cancelled),
// the current version keeps running. A copy built from source is never
// replaced; it says to git pull and build.
package update

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Repo is where releases are published.
const Repo = "yashsrivastavv/orbyte"

// maxDownload bounds a downloaded file (the DMG is ~20 MB).
const maxDownload = 300 << 20

// Method is how this copy of Orbyte was installed, which decides how it is
// updated.
type Method string

const (
	MethodApp    Method = "app"    // macOS: inside Orbyte.app
	MethodDeb    Method = "deb"    // Linux: the .deb package
	MethodBinary Method = "binary" // a binary from a release archive
	MethodSetup  Method = "setup"  // Windows: Orbyte-Setup.exe, run silently
	MethodStore  Method = "store"  // Microsoft Store, which updates it
	MethodSource Method = "source" // built from source: not updated here
)

// Release is the newest published version.
type Release struct {
	Version string            `json:"version"` // without the "v"
	Tag     string            `json:"tag"`
	Notes   string            `json:"notes"`
	URL     string            `json:"url"`
	At      time.Time         `json:"at"`
	Assets  map[string]string `json:"-"` // name -> download URL
}

// Checker reads releases. API defaults to GitHub; tests point it elsewhere.
type Checker struct {
	API string // e.g. https://api.github.com
	// Web is github.com itself, for when the API refuses (tests point it
	// elsewhere). Empty is https://github.com.
	Web    string
	Client *http.Client
	// Progress, when set, hears how much of a release file has arrived
	// (total is -1 when the server does not say).
	Progress func(done, total int64)
}

func (c Checker) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 60 * time.Second}
}

// Latest returns the newest release.
func (c Checker) Latest(ctx context.Context) (Release, error) {
	api := c.API
	if api == "" {
		api = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", api+"/repos/"+Repo+"/releases/latest", nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "orbyte-updater")
	resp, err := c.client().Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 403 || resp.StatusCode == 429 {
		// GitHub allows 60 API requests an hour per network address without
		// signing in, shared by everyone behind it (an office network uses
		// it up fast). github.com's own release pages are not limited that
		// way, so ask them instead.
		r, err := c.latestFromWeb(ctx)
		if err != nil {
			return Release{}, fmt.Errorf("GitHub is limiting requests from your network (%s), and its release page did not answer either: %v", resp.Status, err)
		}
		return r, nil
	}
	if resp.StatusCode != 200 {
		return Release{}, fmt.Errorf("release check: %s", resp.Status)
	}
	var raw struct {
		Tag       string    `json:"tag_name"`
		Body      string    `json:"body"`
		HTMLURL   string    `json:"html_url"`
		Published time.Time `json:"published_at"`
		Assets    []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
		return Release{}, err
	}
	r := Release{Tag: raw.Tag, Version: strings.TrimPrefix(raw.Tag, "v"), Notes: raw.Body, URL: raw.HTMLURL,
		At: raw.Published, Assets: map[string]string{}}
	for _, a := range raw.Assets {
		r.Assets[a.Name] = a.URL
	}
	return r, nil
}

// latestFromWeb finds the newest release without GitHub's API: the
// /releases/latest page redirects to the newest tag, and that release's
// SHA256SUMS names every file in it (the files have fixed addresses). The
// release notes are not there; the release page has them.
func (c Checker) latestFromWeb(ctx context.Context) (Release, error) {
	web := c.Web
	if web == "" {
		web = "https://github.com"
	}
	base := web + "/" + Repo + "/releases"
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/latest", nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("User-Agent", "orbyte-updater")
	cl := *c.client()
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return Release{}, err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	_, tag, ok := strings.Cut(loc, "/releases/tag/")
	if resp.StatusCode/100 != 3 || !ok || tag == "" {
		return Release{}, fmt.Errorf("releases/latest: %s", resp.Status)
	}
	if t, err := url.PathUnescape(tag); err == nil {
		tag = t
	}
	if strings.ContainsAny(tag, "/?#") {
		return Release{}, fmt.Errorf("releases/latest: odd tag %q", tag)
	}
	dl := base + "/download/" + url.PathEscape(tag) + "/"
	r := Release{Tag: tag, Version: strings.TrimPrefix(tag, "v"), URL: base + "/tag/" + url.PathEscape(tag),
		Assets: map[string]string{"SHA256SUMS": dl + "SHA256SUMS"}}
	err = c.get(ctx, dl+"SHA256SUMS", func(body io.Reader) error {
		sc := bufio.NewScanner(io.LimitReader(body, 1<<20))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) == 2 {
				name := strings.TrimPrefix(f[1], "*")
				if name != "" && !strings.ContainsAny(name, "/\\") {
					r.Assets[name] = dl + url.PathEscape(name)
				}
			}
		}
		return sc.Err()
	})
	if err != nil {
		return Release{}, err
	}
	return r, nil
}

// Newer reports whether version a is newer than b ("0.3.10" > "0.3.9").
// Pre-release and build suffixes are ignored; "dev" is older than anything.
func Newer(a, b string) bool {
	pa, pb := parts(a), parts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parts(v string) [3]int {
	var out [3]int
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	for i, p := range strings.SplitN(v, ".", 3) {
		n, err := strconv.Atoi(p)
		if err != nil {
			return [3]int{}
		}
		out[i] = n
	}
	return out
}

// Detect works out how the running binary was installed.
func Detect(exe, version string) (Method, string) {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if strings.Contains(version, "dev") || strings.Contains(version, "dirty") {
		return MethodSource, "" // built from a working copy: never replaced
	}
	if runtime.GOOS == "darwin" {
		if i := strings.Index(exe, ".app/Contents/"); i >= 0 {
			return MethodApp, exe[:i+len(".app")]
		}
	}
	if runtime.GOOS == "linux" && exe == "/usr/bin/orbyte" {
		if _, err := os.Stat("/var/lib/dpkg/info/orbyte.list"); err == nil {
			return MethodDeb, exe
		}
	}
	if runtime.GOOS == "windows" {
		if strings.Contains(strings.ToLower(exe), `\windowsapps\`) {
			return MethodStore, ""
		}
		// <folder>\bin\orbyte.exe, as Orbyte-Setup.exe installs it.
		dir := filepath.Dir(filepath.Dir(exe))
		if _, err := os.Stat(filepath.Join(dir, "Uninstall.exe")); err == nil {
			return MethodSetup, dir
		}
		return MethodSource, ""
	}
	return MethodBinary, exe
}

// Asset is the release file this method installs from.
func Asset(m Method, version string) string {
	switch m {
	case MethodApp:
		return "Orbyte.dmg"
	case MethodDeb:
		return "orbyte_" + runtime.GOARCH + ".deb"
	case MethodSetup:
		return "Orbyte-Setup.exe"
	case MethodBinary:
		return fmt.Sprintf("orbyte_%s_%s_%s.tar.gz", version, runtime.GOOS, runtime.GOARCH)
	}
	return ""
}

// Download fetches a release asset into dir, and checks it against the
// release's SHA256SUMS. Only https URLs on github.com hosts are fetched.
func (c Checker) Download(ctx context.Context, r Release, name, dir string) (string, error) {
	src, ok := r.Assets[name]
	if !ok {
		return "", fmt.Errorf("the %s release has no %s", r.Tag, name)
	}
	sums, ok := r.Assets["SHA256SUMS"]
	if !ok {
		return "", fmt.Errorf("the %s release has no SHA256SUMS to check %s against", r.Tag, name)
	}
	var want string
	if err := c.get(ctx, sums, func(body io.Reader) error {
		sc := bufio.NewScanner(io.LimitReader(body, 1<<20))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) == 2 && strings.TrimPrefix(strings.TrimPrefix(f[1], "*"), "./") == name {
				want = strings.ToLower(f[0])
			}
		}
		return sc.Err()
	}); err != nil {
		return "", err
	}
	if len(want) != 64 {
		return "", fmt.Errorf("SHA256SUMS does not list %s", name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, name)
	tmp := dst + ".part"
	h := sha256.New()
	err := c.getProgress(ctx, src, c.Progress, func(body io.Reader) error {
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, maxDownload+1))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil && n > maxDownload {
			err = errors.New("download too large")
		}
		return err
	})
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		os.Remove(tmp)
		return "", fmt.Errorf("%s does not match its SHA256SUMS entry (got %s…), not installing it", name, got[:12])
	}
	return dst, os.Rename(tmp, dst)
}

// progressReader reports how much of a download has arrived.
type progressReader struct {
	r           io.Reader
	done, total int64
	fn          func(done, total int64)
	last        time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if now := time.Now(); err != nil || now.Sub(p.last) > 150*time.Millisecond {
		p.last = now
		p.fn(p.done, p.total)
	}
	return n, err
}

func (c Checker) get(ctx context.Context, raw string, read func(io.Reader) error) error {
	return c.getProgress(ctx, raw, nil, read)
}

func (c Checker) getProgress(ctx context.Context, raw string, progress func(done, total int64), read func(io.Reader) error) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if c.API == "" && (u.Scheme != "https" || !(u.Hostname() == "github.com" || strings.HasSuffix(u.Hostname(), ".github.com") ||
		strings.HasSuffix(u.Hostname(), ".githubusercontent.com"))) {
		return fmt.Errorf("refusing to download from %s", u.Host)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "orbyte-updater")
	cl := *c.client()
	cl.Timeout = 10 * time.Minute
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download %s: %s", filepath.Base(u.Path), resp.Status)
	}
	if progress != nil {
		progress(0, resp.ContentLength)
		return read(&progressReader{r: resp.Body, total: resp.ContentLength, fn: progress})
	}
	return read(resp.Body)
}

// ExtractBinary takes the orbyte binary out of a release .tar.gz and writes
// it next to exe as exe+".new", ready to rename over it.
func ExtractBinary(archive, exe string) (string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return "", errors.New("the archive has no orbyte binary")
		}
		if err != nil {
			return "", err
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != "orbyte" {
			continue
		}
		out := exe + ".new"
		w, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return "", fmt.Errorf("cannot write next to %s: %w", exe, err)
		}
		_, err = io.Copy(w, io.LimitReader(tr, maxDownload))
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(out)
			return "", err
		}
		return out, nil
	}
}

// SwapBinary moves the extracted binary (exe+".new") over exe. The running
// daemon keeps its old copy open until it restarts into the new one.
func SwapBinary(exe string) error {
	if err := os.Rename(exe+".new", exe); err != nil {
		os.Remove(exe + ".new")
		return fmt.Errorf("replace %s: %w", exe, err)
	}
	return nil
}

// SwapApp replaces the installed app bundle with the staged one
// (.Orbyte-update.app next to it), keeping the old one until the move works.
func SwapApp(app string) error {
	parent := filepath.Dir(app)
	staged := filepath.Join(parent, ".Orbyte-update.app")
	old := filepath.Join(parent, ".Orbyte-old.app")
	os.RemoveAll(old)
	if err := os.Rename(app, old); err != nil {
		return fmt.Errorf("move the old app aside: %w", err)
	}
	if err := os.Rename(staged, app); err != nil {
		os.Rename(old, app) //nolint:errcheck // put it back
		return fmt.Errorf("move the new app in: %w", err)
	}
	os.RemoveAll(old)
	return nil
}

// privileged runs a command as root through pkexec, which asks for your
// password in the system's dialog. A variable so tests can stand in.
var privileged = func(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "pkexec", args...).CombinedOutput()
}

// InstallDeb installs a downloaded .deb. dpkg puts it in place in seconds:
// Orbyte's dependencies came with the first install, so apt's look at every
// package list (the slow part) is only needed when dpkg reports one missing
// or the package database is busy; then apt finishes the job, waiting up to a
// minute for the database.
// missingRecommends lists the packages deb recommends that are not
// installed. Any doubt (no dpkg-deb, no dpkg-query) counts as none missing.
var missingRecommends = func(ctx context.Context, deb string) []string {
	out, err := exec.CommandContext(ctx, "dpkg-deb", "-f", deb, "Recommends").Output()
	if err != nil {
		return nil
	}
	var missing []string
	for _, alt := range strings.Split(strings.TrimSpace(string(out)), ",") {
		name := strings.Fields(strings.TrimSpace(strings.Split(alt, "|")[0]))
		if len(name) == 0 {
			continue
		}
		st, err := exec.CommandContext(ctx, "dpkg-query", "-W", "-f=${Status}", name[0]).Output()
		if err != nil || !strings.Contains(string(st), "install ok installed") {
			missing = append(missing, name[0])
		}
	}
	return missing
}

func InstallDeb(ctx context.Context, deb string) error {
	if _, err := exec.LookPath("pkexec"); err != nil {
		return fmt.Errorf("pkexec is not installed; install the update with: sudo apt install %s", ShellQuote(deb))
	}
	cancelled := func(err error) bool {
		var ee *exec.ExitError
		return errors.As(err, &ee) && (ee.ExitCode() == 126 || ee.ExitCode() == 127)
	}
	// dpkg is fastest, but it installs nothing else: when the new version
	// recommends a package you do not have yet (libsecret-tools, for keeping
	// tokens in your keyring), go through apt, which installs it too.
	var out []byte
	err := errors.New("apt first")
	if missing := missingRecommends(ctx, deb); len(missing) == 0 {
		out, err = privileged(ctx, "/usr/bin/dpkg", "-i", deb)
		if err == nil {
			return nil
		}
		if cancelled(err) {
			return fmt.Errorf("the password dialog was cancelled or could not open; install the update with: sudo apt install %s", ShellQuote(deb))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	out, err = privileged(ctx, "/usr/bin/apt-get", "install", "-y", "--allow-downgrades", "-o", "DPkg::Lock::Timeout=60", deb)
	if err != nil {
		if cancelled(err) {
			return fmt.Errorf("the password dialog was cancelled or could not open; install the update with: sudo apt install %s", ShellQuote(deb))
		}
		tail := strings.TrimSpace(string(out))
		if len(tail) > 400 {
			tail = "…" + tail[len(tail)-400:]
		}
		return fmt.Errorf("apt could not install the update: %s", tail)
	}
	return nil
}

// ShellQuote quotes s for a POSIX shell.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
