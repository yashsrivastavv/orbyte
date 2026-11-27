// Package config resolves ORBYTE's data directory and daemon address.
package config

import (
	"os"
	"path/filepath"
)

// DefaultAddr is the loopback address the daemon listens on.
const DefaultAddr = "127.0.0.1:7733"

// Config is resolved once at startup from the environment.
type Config struct {
	DataDir string // ~/.orbyte unless ORBYTE_DATA_DIR is set
	Addr    string // ORBYTE_ADDR or DefaultAddr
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
	return Config{DataDir: dir, Addr: addr}, nil
}

// StatePath is the JSON store file.
func (c Config) StatePath() string { return filepath.Join(c.DataDir, "state.json") }

// WorktreeRoot is where mission worktrees are created.
func (c Config) WorktreeRoot() string { return filepath.Join(c.DataDir, "worktrees") }

// LogPath is the daemon log file.
func (c Config) LogPath() string { return filepath.Join(c.DataDir, "daemon.log") }
