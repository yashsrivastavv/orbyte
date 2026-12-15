// Package config resolves Orbyte's data directory and daemon address.
package config

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultAddr is the loopback address the daemon listens on.
const DefaultAddr = "127.0.0.1:7733"

// DefaultJQL picks tickets labelled for Orbyte that are not done yet.
const DefaultJQL = "labels = orbyte AND statusCategory != Done ORDER BY priority DESC, updated DESC"

// Config is resolved once at startup from the environment.
type Config struct {
	DataDir string // ~/.orbyte unless ORBYTE_DATA_DIR is set
	Addr    string // ORBYTE_ADDR or DefaultAddr
	Jira    Jira
	SCM     SCM
	// MaxAgents caps concurrently running agents (ORBYTE_MAX_AGENTS, default 6, 0 = no cap).
	MaxAgents int
}

// SCM holds code-host settings. GitLab can be self-hosted via GitLabURL.
type SCM struct {
	GitHubToken, GitHubAPIURL string
	// GitHubTokenFrom says where the token came from when not from env.
	GitHubTokenFrom string
	// GitLabTokenFrom is "orbyte" when the token was saved in Settings.
	GitLabTokenFrom        string
	GitLabURL, GitLabToken string
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// Jira settings. The token stays in the daemon and is never logged.
type Jira struct {
	URL, Email, Token string
	// TokenFrom is "orbyte" when the token was saved in Settings.
	TokenFrom string
	JQL       string // ORBYTE_JIRA_JQL or DefaultJQL
	// StartStatus, when set (e.g. "In Progress"), moves a ticket there and adds
	// a comment when a Dev agent starts on it. Off by default.
	StartStatus string
}

// Load reads ORBYTE_DATA_DIR and ORBYTE_ADDR.
func Load() (Config, error) {
	dir := os.Getenv("ORBYTE_DATA_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Config{}, err
		}
		dir = filepath.Join(home, ".orbyte")
	}
	addr := os.Getenv("ORBYTE_ADDR")
	if addr == "" {
		addr = DefaultAddr
	}
	jql := os.Getenv("ORBYTE_JIRA_JQL")
	if jql == "" {
		jql = DefaultJQL
	}
	maxAgents := 6
	if v := os.Getenv("ORBYTE_MAX_AGENTS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return Config{}, fmt.Errorf("ORBYTE_MAX_AGENTS must be a number >= 0, got %q", v)
		}
		maxAgents = n
	}
	scm := SCM{
		GitHubToken:  firstEnv("ORBYTE_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"),
		GitHubAPIURL: os.Getenv("ORBYTE_GITHUB_API_URL"),
		GitLabURL:    os.Getenv("ORBYTE_GITLAB_URL"),
		GitLabToken:  firstEnv("ORBYTE_GITLAB_TOKEN", "GITLAB_TOKEN"),
	}
	if scm.GitHubToken == "" {
		scm.GitHubToken, scm.GitHubTokenFrom = GHToken(scm.GitHubAPIURL), "gh auth token"
		if scm.GitHubToken == "" {
			scm.GitHubTokenFrom = ""
		}
	}
	return Config{DataDir: dir, Addr: addr, SCM: scm, MaxAgents: maxAgents, Jira: Jira{
		URL: os.Getenv("ORBYTE_JIRA_URL"), Email: os.Getenv("ORBYTE_JIRA_EMAIL"), Token: os.Getenv("ORBYTE_JIRA_TOKEN"),
		JQL: jql, StartStatus: os.Getenv("ORBYTE_JIRA_START_STATUS"),
	}}, nil
}

// StatePath is the JSON store file.
func (c Config) StatePath() string { return filepath.Join(c.DataDir, "state.json") }

// WorktreeRoot is where mission worktrees are created.
func (c Config) WorktreeRoot() string { return filepath.Join(c.DataDir, "worktrees") }

// SetupMarkerPath records that `orbyte setup` completed the trust step.
func (c Config) SetupMarkerPath() string { return filepath.Join(c.DataDir, "setup.json") }

// LogPath is the daemon log file.
func (c Config) LogPath() string { return filepath.Join(c.DataDir, "daemon.log") }

// SettingsPath is the file the Settings page saves to.
func (c Config) SettingsPath() string { return filepath.Join(c.DataDir, "settings.json") }

// GHToken asks the GitHub CLI for its login token, so people who use
// `gh auth login` need no extra setup. Empty when gh is missing or logged out.
func GHToken(apiURL string) string {
	if os.Getenv("ORBYTE_NO_GH") != "" {
		return ""
	}
	path, err := exec.LookPath("gh")
	if err != nil {
		return ""
	}
	args := []string{"auth", "token"}
	if u, err := url.Parse(apiURL); err == nil && u.Hostname() != "" && u.Hostname() != "api.github.com" {
		args = append(args, "--hostname", u.Hostname())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
