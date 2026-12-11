package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Claude Code updates: the version installed on this computer, the newest
// one published, and an Update button that runs `claude update`. Agents
// already running keep the version they started with until restarted.

// claudeLatestURL is where the newest version is read (npm's record of the
// package). ORBYTE_CLAUDE_LATEST_URL points it at a company mirror.
const claudeLatestURL = "https://registry.npmjs.org/@anthropic-ai/claude-code/latest"

// ClaudeCodeInfo is the state the page shows.
type ClaudeCodeInfo struct {
	Installed  string    `json:"installed,omitempty"`
	Latest     string    `json:"latest,omitempty"`
	Available  bool      `json:"available"`
	Path       string    `json:"path,omitempty"`
	State      string    `json:"state,omitempty"` // "", updating, updated, failed
	Message    string    `json:"message,omitempty"`
	CheckError string    `json:"checkError,omitempty"`
	CheckedAt  time.Time `json:"checkedAt,omitempty"`
}

type claudeUpdater struct {
	mu   sync.Mutex
	info ClaudeCodeInfo
	// Overridable in tests.
	bin       func() string
	latestURL string
	client    *http.Client
}

var versionRE = regexp.MustCompile(`\d+\.\d+\.\d+`)

// claudeBin finds the claude command, also where installers put it when the
// app was started without the user's PATH.
func claudeBin() string {
	if p := findCLI([]string{"claude"}); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{filepath.Join(home, ".claude/local/claude"), filepath.Join(home, ".npm-global/bin/claude")} {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

func (u *claudeUpdater) installed(ctx context.Context) (string, string) {
	bin := u.bin()
	if bin == "" {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", bin
	}
	return versionRE.FindString(string(out)), bin
}

func (u *claudeUpdater) latest(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u.latestURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return "", errors.New("could not reach " + req.URL.Host)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errors.New(req.URL.Host + " answered " + resp.Status)
	}
	var v struct{ Version string }
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || !versionRE.MatchString(v.Version) {
		return "", errors.New("no version in " + req.URL.Host + "'s answer")
	}
	return v.Version, nil
}

// newerVersion reports whether a is newer than b (both x.y.z).
func newerVersion(a, b string) bool {
	pa, pb := strings.Split(versionRE.FindString(a), "."), strings.Split(versionRE.FindString(b), ".")
	if len(pa) != 3 || len(pb) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// check refreshes the versions; a recent check is reused unless force.
func (u *claudeUpdater) check(ctx context.Context, force bool) ClaudeCodeInfo {
	u.mu.Lock()
	if !force && time.Since(u.info.CheckedAt) < time.Hour || u.info.State == "updating" {
		defer u.mu.Unlock()
		return u.info
	}
	u.mu.Unlock()
	inst, bin := u.installed(ctx)
	latest, err := u.latest(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.info.Installed, u.info.Path, u.info.CheckedAt = inst, bin, time.Now()
	u.info.CheckError = ""
	if err != nil {
		u.info.CheckError = err.Error()
	} else {
		u.info.Latest = latest
	}
	u.info.Available = inst != "" && u.info.Latest != "" && newerVersion(u.info.Latest, inst)
	return u.info
}

// update runs `claude update` in the background.
func (u *claudeUpdater) update() error {
	u.mu.Lock()
	if u.info.State == "updating" {
		u.mu.Unlock()
		return errors.New("Claude Code is already updating")
	}
	bin := u.bin()
	if bin == "" {
		u.mu.Unlock()
		return errors.New("Claude Code is not installed on this computer")
	}
	from := u.info.Installed
	u.info.State, u.info.Message = "updating", "Updating Claude Code…"
	u.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, bin, "update").CombinedOutput()
		now, _ := u.installed(context.Background())
		u.mu.Lock()
		defer u.mu.Unlock()
		u.info.Installed = now
		u.info.Available = now != "" && u.info.Latest != "" && newerVersion(u.info.Latest, now)
		switch {
		case err == nil && now != "" && now != from:
			u.info.State, u.info.Message = "updated", "Updated to "+now+". Restart an agent to use it; new agents start with it."
		case err == nil:
			u.info.State, u.info.Message = "updated", lastLines(string(out), 3)
			if u.info.Message == "" {
				u.info.Message = "Claude Code is up to date."
			}
		default:
			msg := lastLines(string(out), 4)
			if msg == "" {
				msg = err.Error()
			}
			u.info.State, u.info.Message = "failed", msg
		}
	}()
	return nil
}

// lastLines keeps the last n non-empty lines of a command's output, without
// terminal colours.
func lastLines(s string, n int) string {
	s = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(s, "")
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(strings.TrimRight(l, "\r")); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (s *Server) claudeUpdateRoutes(mux *http.ServeMux) {
	s.ccOnce.Do(func() {
		if s.ClaudeUpdates == nil {
			url := claudeLatestURL
			if v := strings.TrimSpace(os.Getenv("ORBYTE_CLAUDE_LATEST_URL")); v != "" {
				url = v
			}
			s.ClaudeUpdates = &claudeUpdater{bin: claudeBin, latestURL: url, client: &http.Client{}}
		}
	})
	mux.HandleFunc("GET /api/v1/claude-code", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.ClaudeUpdates.check(r.Context(), r.URL.Query().Get("refresh") == "1"))
	})
	mux.HandleFunc("POST /api/v1/claude-code/update", func(w http.ResponseWriter, r *http.Request) {
		if err := s.ClaudeUpdates.update(); err != nil {
			writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 202, s.ClaudeUpdates.check(r.Context(), false))
	})
}
