// Package config resolves ORBYTE's data directory and daemon address.
package config

import (
	"os"
	"path/filepath"
)

// DefaultAddr is the loopback address the daemon listens on.
const DefaultAddr = "127.0.0.1:7733"

// DefaultJQL picks tickets labelled for ORBYTE that are not done yet.
const DefaultJQL = "labels = orbyte AND statusCategory != Done ORDER BY priority DESC, updated DESC"

// Config is resolved once at startup from the environment.
type Config struct {
	DataDir string // ~/.orbyte unless ORBYTE_DATA_DIR is set
	Addr    string // ORBYTE_ADDR or DefaultAddr
	Jira    Jira
}

// Jira settings. The token stays in the daemon and is never logged.
type Jira struct {
	URL, Email, Token string
	JQL               string // ORBYTE_JIRA_JQL or DefaultJQL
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
	return Config{DataDir: dir, Addr: addr, Jira: Jira{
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
