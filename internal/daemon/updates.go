package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/update"
)

// In-app updates (Settings › Updates, and the sidebar's "Update available").
//
// The daemon looks for a newer release a few seconds after it starts and every
// hour, and again when you open Settings if the last look is older than ten
// minutes (Settings › Updates › Check for updates, ORBYTE_UPDATE_CHECK=0 turns
// it off). One look is a single small GitHub API request (well under a second); when
// the API refuses (its hourly limit per network), github.com's release page
// and the release's SHA256SUMS are read instead.
//
// Updating is two steps, each started by you. Downloading fetches the release
// file for how Orbyte was installed and checks it against the release's
// SHA256SUMS; then the app shows what is new and asks to restart. Installing
// checks the file again, puts it in place while this daemon keeps running,
// then restarts in place into the new version.

const (
	updateEvery = time.Hour
	updateFirst = 5 * time.Second
	// updateStale: opening Settings looks again when the last look is older.
	updateStale = 10 * time.Minute
)

type updates struct {
	mu        sync.Mutex
	latest    *update.Release
	checkedAt time.Time
	checkErr  string
	state     string // "", "downloading", "verifying", "ready", "installing", "restarting", "failed"
	message   string
	done      int64  // bytes downloaded so far
	total     int64  // size of the download, or -1 when unknown
	file      string // the downloaded and checked release file
	fileFor   string // its version
	fileSum   string // its SHA-256, checked again before it is installed
	last      string // how the previous install went, read at start
	lastAt    time.Time
	lastOK    bool
}

// UpdateView is what the app shows in Settings › Updates.
type UpdateView struct {
	Current    string    `json:"current"`
	Latest     string    `json:"latest,omitempty"`
	Available  bool      `json:"available"`
	Notes      string    `json:"notes,omitempty"`
	URL        string    `json:"url,omitempty"`
	Published  time.Time `json:"published,omitempty"`
	CheckedAt  time.Time `json:"checkedAt,omitempty"`
	CheckError string    `json:"checkError,omitempty"`
	Method     string    `json:"method"`
	CanInstall bool      `json:"canInstall"`
	Why        string    `json:"why,omitempty"` // why it cannot install here
	State      string    `json:"state,omitempty"`
	Message    string    `json:"message,omitempty"`
	// Ready: the latest version is downloaded and waits for the restart.
	Ready bool `json:"ready,omitempty"`
	// Download progress while State is "downloading".
	Done       int64  `json:"done,omitempty"`
	Total      int64  `json:"total,omitempty"`
	LastResult string `json:"lastResult,omitempty"`
	Check      bool   `json:"check"`
}

func (s *Server) updateCheckOn() bool {
	if st := s.Sessions.Settings; st != nil {
		return st.UpdateCheck()
	}
	return os.Getenv("ORBYTE_UPDATE_CHECK") != "0"
}

func (s *Server) updateDir() string {
	if s.UpdateDir != "" {
		return s.UpdateDir
	}
	return filepath.Join(os.TempDir(), "orbyte-update")
}

func (s *Server) updateResultFile() string { return filepath.Join(s.updateDir(), "result.txt") }

func (s *Server) exe() string {
	if s.Exe != "" {
		return s.Exe
	}
	e, _ := os.Executable()
	return e
}

// updatedNews is how long "Updated to …" shows after an update.
var updatedNews = 2 * time.Minute

// updateLoop checks for releases in the background.
func (s *Server) updateLoop(ctx context.Context) {
	if raw, err := os.ReadFile(s.updateResultFile()); err == nil {
		res := strings.TrimSpace(string(raw))
		s.upd.mu.Lock()
		if res == "ok" {
			s.upd.last = "Updated to " + Version + "."
		} else {
			s.upd.last = "The last update did not finish: " + res
		}
		s.upd.lastAt, s.upd.lastOK = time.Now(), res == "ok"
		s.upd.mu.Unlock()
		os.Remove(s.updateResultFile())
		s.Log.Info("update result", "result", res, "version", Version)
	}
	first := time.NewTimer(updateFirst)
	defer first.Stop()
	select {
	case <-ctx.Done():
		return
	case <-first.C:
	}
	t := time.NewTicker(updateEvery)
	defer t.Stop()
	for {
		if s.updateCheckOn() {
			s.checkUpdate(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) checkUpdate(ctx context.Context) {
	// Short: GitHub answers in well under a second, so a blocked network
	// should say so quickly instead of leaving "Checking…" up.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := update.Checker{API: s.UpdateAPI}.Latest(ctx)
	s.upd.mu.Lock()
	defer s.upd.mu.Unlock()
	s.upd.checkedAt = time.Now()
	if err != nil {
		s.upd.checkErr = err.Error()
		s.Log.Debug("update check", "err", err)
		return
	}
	s.upd.checkErr = ""
	s.upd.latest = &r
	if s.upd.state == "ready" && s.upd.fileFor != r.Version {
		s.upd.state, s.upd.message = "", "" // a newer one came out meanwhile
	}
}

func (s *Server) updateView() UpdateView {
	m, _ := update.Detect(s.exe(), Version)
	v := UpdateView{Current: Version, Method: string(m), Check: s.updateCheckOn()}
	s.upd.mu.Lock()
	defer s.upd.mu.Unlock()
	v.CheckedAt, v.CheckError, v.State, v.Message, v.LastResult = s.upd.checkedAt, s.upd.checkErr, s.upd.state, s.upd.message, s.upd.last
	// "Updated to …" is news just after the restart, not for as long as
	// Orbyte runs; a failed install stays a day, so you see it.
	if keep := map[bool]time.Duration{true: updatedNews, false: 24 * time.Hour}[s.upd.lastOK]; s.upd.last != "" && time.Since(s.upd.lastAt) > keep {
		v.LastResult = ""
	}
	v.Done, v.Total = s.upd.done, s.upd.total
	if r := s.upd.latest; r != nil {
		v.Latest, v.Notes, v.URL, v.Published = r.Version, r.Notes, r.URL, r.At
		v.Available = update.Newer(r.Version, Version)
		if s.upd.file != "" && s.upd.fileFor == r.Version {
			_, err := os.Stat(s.upd.file)
			v.Ready = err == nil
		}
		if v.State == "ready" && !v.Ready {
			v.State, v.Message = "", "" // the file was cleaned away: download it again
		}
	}
	switch m {
	case update.MethodSource:
		v.Why = "This copy was built from source. Update with: git pull && go build -o \"$(which orbyte)\" ./cmd/orbyte"
	case update.MethodStore:
		v.Why = "This copy is from the Microsoft Store, which updates it."
	case update.MethodApp, update.MethodDeb, update.MethodBinary, update.MethodSetup:
		if v.Available {
			if _, ok := s.upd.latest.Assets[update.Asset(m, s.upd.latest.Version)]; ok {
				v.CanInstall = true
			} else {
				v.Why = "This release has no file for this computer; download it from the release page."
			}
		}
	}
	if m == update.MethodApp && runtime.GOOS != "darwin" {
		v.CanInstall = false
	}
	return v
}

func (s *Server) updateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/update", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("refresh") {
		case "1":
			s.checkUpdate(r.Context())
		case "stale":
			// Only when the last look is old; the app asks this when Settings opens.
			s.upd.mu.Lock()
			old := time.Since(s.upd.checkedAt) > updateStale
			s.upd.mu.Unlock()
			if old && s.updateCheckOn() {
				s.checkUpdate(r.Context())
			}
		}
		writeJSON(w, 200, s.updateView())
	})
	// begin claims the update for one request at a time.
	begin := func(w http.ResponseWriter, r *http.Request, run func(context.Context, update.Release)) {
		var req struct{}
		_ = decode(r, &req)
		v := s.updateView()
		if !v.CanInstall {
			why := v.Why
			if why == "" {
				why = "No update to install."
			}
			writeErr(w, errors.New(why))
			return
		}
		s.upd.mu.Lock()
		switch s.upd.state {
		case "downloading", "verifying", "installing", "restarting":
			s.upd.mu.Unlock()
			writeErr(w, errors.New("an update is already being installed"))
			return
		}
		rel := *s.upd.latest
		if v.Ready {
			s.upd.state, s.upd.message = "installing", "Installing Orbyte "+rel.Version+"…"
		} else {
			s.upd.state, s.upd.message = "downloading", "Downloading Orbyte "+rel.Version+"…"
			s.upd.done, s.upd.total = 0, -1
		}
		s.upd.mu.Unlock()
		go run(context.WithoutCancel(r.Context()), rel)
		writeJSON(w, 202, s.updateView())
	}
	// Download it and wait: the app then asks to restart.
	mux.HandleFunc("POST /api/v1/update/download", func(w http.ResponseWriter, r *http.Request) {
		if v := s.updateView(); v.Ready {
			s.setUpdateState("ready", "")
			writeJSON(w, 200, s.updateView())
			return
		}
		begin(w, r, func(ctx context.Context, rel update.Release) {
			if _, err := s.downloadUpdate(ctx, rel); err != nil {
				s.setUpdateState("failed", err.Error())
				return
			}
			s.setUpdateState("ready", "")
		})
	})
	// Install it (downloading it first if it is not here yet) and restart.
	mux.HandleFunc("POST /api/v1/update/install", func(w http.ResponseWriter, r *http.Request) {
		begin(w, r, s.installUpdate)
	})
}

func (s *Server) setUpdateState(state, msg string) {
	s.upd.mu.Lock()
	s.upd.state, s.upd.message = state, msg
	s.upd.mu.Unlock()
	if state == "failed" {
		s.Log.Warn("update failed", "err", msg)
	}
}

// downloadUpdate returns the release's file for this computer, checked
// against its SHA256SUMS. One already downloaded is used if it is unchanged.
func (s *Server) downloadUpdate(ctx context.Context, rel update.Release) (string, error) {
	s.upd.mu.Lock()
	have, sum := s.upd.file, s.upd.fileSum
	if s.upd.fileFor != rel.Version {
		have = ""
	}
	s.upd.mu.Unlock()
	if have != "" {
		if got, err := fileSum(have); err == nil && got == sum {
			return have, nil
		}
	}
	// Earlier downloads are of no more use.
	old, _ := filepath.Glob(filepath.Join(s.updateDir(), "v*"))
	for _, d := range old {
		os.RemoveAll(d)
	}
	m, _ := update.Detect(s.realExe(), Version)
	progress := func(done, total int64) {
		s.upd.mu.Lock()
		s.upd.done, s.upd.total = done, total
		if total > 0 && done >= total {
			s.upd.state, s.upd.message = "verifying", "Checking the download…"
		} else {
			s.upd.state, s.upd.message = "downloading", "Downloading Orbyte "+rel.Version+"…"
		}
		s.upd.mu.Unlock()
	}
	began := time.Now()
	file, err := update.Checker{API: s.UpdateAPI, Progress: progress}.Download(ctx, rel, update.Asset(m, rel.Version), filepath.Join(s.updateDir(), "v"+rel.Version))
	if err != nil {
		return "", err
	}
	if sum, err = fileSum(file); err != nil {
		return "", err
	}
	s.Log.Info("update downloaded", "to", rel.Version, "took", time.Since(began).Round(time.Millisecond).String())
	s.upd.mu.Lock()
	s.upd.file, s.upd.fileFor, s.upd.fileSum = file, rel.Version, sum
	s.upd.mu.Unlock()
	return file, nil
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Server) realExe() string {
	exe := s.exe()
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real
	}
	return exe
}

// installUpdate puts the new version in place while the daemon keeps running
// (downloading it first if needed), then restarts into it. If any step
// fails, the current version keeps running and the app shows why; the
// download stays, so trying again is quick.
func (s *Server) installUpdate(ctx context.Context, rel update.Release) {
	m, target := update.Detect(s.realExe(), Version)
	// How long each step took goes to the log, so a slow update can be told
	// apart: download, install (and the password dialog), restart.
	began, stepAt := time.Now(), time.Now()
	step := func(name string) {
		s.Log.Info("update step done", "step", name, "took", time.Since(stepAt).Round(time.Millisecond).String(), "to", rel.Version)
		stepAt = time.Now()
	}
	dir := filepath.Join(s.updateDir(), "v"+rel.Version)
	file, err := s.downloadUpdate(ctx, rel)
	if err != nil {
		s.setUpdateState("failed", err.Error())
		return
	}
	step("download")
	s.setUpdateState("installing", "Installing Orbyte "+rel.Version+"…")
	switch m {
	case update.MethodBinary:
		if _, err = update.ExtractBinary(file, target); err == nil {
			err = update.SwapBinary(target)
		}
	case update.MethodApp:
		if err = stageApp(ctx, file, target); err == nil {
			err = update.SwapApp(target)
		}
	case update.MethodDeb:
		s.setUpdateState("installing", "Enter your password in the system dialog to install Orbyte "+rel.Version+" (it may open behind this window).")
		ictx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		err = update.InstallDeb(ictx, file)
		cancel()
	case update.MethodSetup:
		// The installer moves the running program aside and puts the new
		// one in its place; agents keep the one they started with.
		ictx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		if err = exec.CommandContext(ictx, file, "/S").Run(); err != nil {
			err = fmt.Errorf("the installer did not finish: %w", err)
		}
		cancel()
	default:
		err = errors.New("this copy cannot update itself")
	}
	if err != nil {
		s.setUpdateState("failed", err.Error())
		return
	}
	step("install")
	s.Log.Info("update installed", "to", rel.Version, "took", time.Since(began).Round(time.Millisecond).String())
	os.RemoveAll(dir) // the restart below replaces this process; defers do not run
	os.MkdirAll(s.updateDir(), 0o700)
	os.WriteFile(s.updateResultFile(), []byte("ok\n"), 0o600)
	s.setUpdateState("restarting", "Restarting into Orbyte "+rel.Version+"…")
	s.Log.Info("update installed; restarting", "to", rel.Version, "method", m)
	time.Sleep(700 * time.Millisecond) // let the app read the state
	switch {
	case s.Restart != nil:
		s.Restart()
	case s.Shutdown != nil:
		s.Shutdown()
	}
}

// stageApp copies Orbyte.app out of the DMG next to the installed app, as
// .Orbyte-update.app, for the finishing script to swap in.
func stageApp(ctx context.Context, dmg, app string) error {
	parent := filepath.Dir(app)
	probe := filepath.Join(parent, ".orbyte-write-test")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		return fmt.Errorf("cannot write to %s; move Orbyte.app to a folder you can write to, or install the update from the release page", parent)
	}
	os.Remove(probe)
	mnt, err := os.MkdirTemp("", "orbyte-dmg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(mnt)
	if out, err := exec.CommandContext(ctx, "hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mnt, dmg).CombinedOutput(); err != nil {
		return fmt.Errorf("open the disk image: %v: %s", err, strings.TrimSpace(string(out)))
	}
	defer exec.Command("hdiutil", "detach", "-quiet", mnt).Run() //nolint:errcheck
	src := filepath.Join(mnt, "Orbyte.app")
	if _, err := os.Stat(src); err != nil {
		return errors.New("the disk image has no Orbyte.app")
	}
	dst := filepath.Join(parent, ".Orbyte-update.app")
	os.RemoveAll(dst)
	if out, err := exec.CommandContext(ctx, "ditto", src, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("copy the new app: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.CommandContext(ctx, "codesign", "--verify", "--deep", "--strict", dst).CombinedOutput(); err != nil {
		os.RemoveAll(dst)
		return fmt.Errorf("the new app's signature does not check out: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
