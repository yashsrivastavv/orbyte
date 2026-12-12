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

	"github.com/yashsrivastavv/orbyte/internal/limits"
	"github.com/yashsrivastavv/orbyte/internal/ui"
)

// Agent updates (Claude Code, Codex): the version installed on this
// computer, the newest one published, and an Update button. Agents already
// running keep the version they started with until restarted.

// Where the newest versions are read (npm's record of each package).
// ORBYTE_CLAUDE_LATEST_URL / ORBYTE_CODEX_LATEST_URL point them at a mirror.
const (
	claudeLatestURL = "https://registry.npmjs.org/@anthropic-ai/claude-code/latest"
	codexLatestURL  = "https://registry.npmjs.org/@openai/codex/latest"
)

// ClaudeCodeInfo is the state the page shows for one agent.
type ClaudeCodeInfo struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Icon       string    `json:"icon,omitempty"`     // the agent's icon, when the app has one
	IconDark   string    `json:"iconDark,omitempty"` // its dark-theme version, when it has a pair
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
	// updateArgs is the command that updates the agent installed at bin.
	updateArgs func(bin string) []string
	// optional: shown only when installed.
	optional bool
}

// codexBin finds the codex command.
func codexBin() string { return findCLI([]string{"codex"}) }

// codexUpdate updates Codex the way it was installed: Homebrew or npm.
func codexUpdate(bin string) []string {
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		real = bin
	}
	switch {
	case strings.Contains(real, "/Caskroom/"):
		return []string{"brew", "upgrade", "--cask", "codex"}
	case strings.Contains(real, "/Cellar/"):
		return []string{"brew", "upgrade", "codex"}
	}
	return []string{"npm", "install", "-g", "@openai/codex@latest"}
}

func newAgentUpdaters() []*claudeUpdater {
	env := func(k, def string) string {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
		return def
	}
	cl := &http.Client{}
	return []*claudeUpdater{
		{info: ClaudeCodeInfo{ID: "claude", Label: "Claude Code"}, bin: claudeBin, latestURL: env("ORBYTE_CLAUDE_LATEST_URL", claudeLatestURL), client: cl,
			updateArgs: func(bin string) []string { return []string{bin, "update"} }},
		{info: ClaudeCodeInfo{ID: "codex", Label: "Codex"}, bin: codexBin, latestURL: env("ORBYTE_CODEX_LATEST_URL", codexLatestURL), client: cl,
			updateArgs: codexUpdate, optional: true},
	}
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
		return errors.New(u.info.Label + " is already updating")
	}
	bin := u.bin()
	label := u.info.Label
	if bin == "" {
		u.mu.Unlock()
		return errors.New(label + " is not installed on this computer")
	}
	args := u.updateArgs(bin)
	if p := findCLI(args[:1]); p != "" {
		args[0] = p
	}
	from := u.info.Installed
	u.info.State, u.info.Message = "updating", "Updating "+label+"…"
	u.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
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
				u.info.Message = label + " is up to date."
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

func (s *Server) agentUpdater(id string) *claudeUpdater {
	for _, u := range s.AgentUpdates {
		if u.info.ID == id {
			return u
		}
	}
	return nil
}

func (s *Server) claudeUpdateRoutes(mux *http.ServeMux) {
	s.ccOnce.Do(func() {
		if s.AgentUpdates == nil {
			s.AgentUpdates = newAgentUpdaters()
		}
	})
	// Every agent CLI on this computer (Claude Code always, Codex when installed).
	mux.HandleFunc("GET /api/v1/agent-updates", func(w http.ResponseWriter, r *http.Request) {
		force := r.URL.Query().Get("refresh") == "1"
		out := []ClaudeCodeInfo{}
		for _, u := range s.AgentUpdates {
			if i := u.check(r.Context(), force); i.Installed != "" || !u.optional {
				i.Icon, i.IconDark = ui.AgentIcon(i.ID)
				out = append(out, i)
			}
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("POST /api/v1/agent-updates/{id}/update", func(w http.ResponseWriter, r *http.Request) {
		u := s.agentUpdater(r.PathValue("id"))
		if u == nil {
			http.NotFound(w, r)
			return
		}
		if err := u.update(); err != nil {
			writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 202, u.check(r.Context(), false))
	})
	// How much of their plan's usage limits the agents have used (5-hour and
	// weekly windows). An agent is left out when it has reported none (an API
	// key or a company gateway has no such limits).
	mux.HandleFunc("GET /api/v1/limits", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		out := []*limits.Limits{}
		if l := limits.Claude(s.DataDir, now); l != nil && s.DataDir != "" {
			out = append(out, l)
		}
		if l := limits.Codex(limits.CodexHome(), now); l != nil {
			out = append(out, l)
		}
		// Why Claude Code has no meter: its status line never ran (no agent
		// started since the update has replied), or it ran with no plan
		// limits to report (an API key or a company gateway).
		why := "not-reported"
		if seen := limits.LastSeen(s.DataDir); seen != nil && !seen.HasLimits {
			why = "no-plan-limits"
		}
		w.Header().Set("X-Orbyte-Claude-Limits", why)
		if r.URL.Query().Get("explain") == "1" {
			writeJSON(w, 200, map[string]any{"limits": out, "claude": why})
			return
		}
		writeJSON(w, 200, out)
	})
	// Earlier names, for Claude Code alone.
	mux.HandleFunc("GET /api/v1/claude-code", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.agentUpdater("claude").check(r.Context(), r.URL.Query().Get("refresh") == "1"))
	})
	mux.HandleFunc("POST /api/v1/claude-code/update", func(w http.ResponseWriter, r *http.Request) {
		u := s.agentUpdater("claude")
		if err := u.update(); err != nil {
			writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 202, u.check(r.Context(), false))
	})
}
