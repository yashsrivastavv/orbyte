// Package settings holds the preferences you change from ORBYTE's Settings
// page, saved by the daemon in ~/.orbyte/settings.json so the board, the CLI,
// Core and the Mac app all read the same values.
//
// An environment variable set in your shell always wins over the file: the
// page shows such a value as set in the shell instead of letting you edit it.
// Credentials are never stored here; they come from your shell, gh or glab.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// File is what settings.json holds. Pointers and empty strings mean "not set
// here", so the default (or the shell) applies.
type File struct {
	MaxAgents     *int              `json:"maxAgents,omitempty"`
	Models        map[string]string `json:"models,omitempty"` // "" = every role; dev, qa, review, core
	AutoReview    *bool             `json:"autoReview,omitempty"`
	CoreAutostart *bool             `json:"coreAutostart,omitempty"`
	Jira          Jira              `json:"jira,omitempty"`
	GitLabURL     string            `json:"gitlabUrl,omitempty"`
	GitHubAPIURL  string            `json:"githubApiUrl,omitempty"`
	Repos         map[string]Repo   `json:"repos,omitempty"`
}

// Jira connection details that are not secret. The API token stays in the
// shell (ORBYTE_JIRA_TOKEN).
type Jira struct {
	URL         string `json:"url,omitempty"`
	Email       string `json:"email,omitempty"`
	JQL         string `json:"jql,omitempty"`
	StartStatus string `json:"startStatus,omitempty"`
}

// Repo holds per-repository preferences, keyed by the repository's path.
type Repo struct {
	BaseBranch string `json:"baseBranch,omitempty"`
	SkipQA     bool   `json:"skipQA,omitempty"`
	SkipReview bool   `json:"skipReview,omitempty"`
}

// Roles that can have a default model, "" meaning every role.
var Roles = []string{"", "dev", "qa", "review", "core"}

// Env names the shell variable behind each setting.
var Env = map[string]string{
	"maxAgents":        "ORBYTE_MAX_AGENTS",
	"model":            "ORBYTE_MODEL",
	"model.dev":        "ORBYTE_MODEL_DEV",
	"model.qa":         "ORBYTE_MODEL_QA",
	"model.review":     "ORBYTE_MODEL_REVIEW",
	"model.core":       "ORBYTE_MODEL_CORE",
	"autoReview":       "ORBYTE_AUTO_REVIEW",
	"coreAutostart":    "ORBYTE_CORE",
	"jira.url":         "ORBYTE_JIRA_URL",
	"jira.email":       "ORBYTE_JIRA_EMAIL",
	"jira.jql":         "ORBYTE_JIRA_JQL",
	"jira.startStatus": "ORBYTE_JIRA_START_STATUS",
	"gitlabUrl":        "ORBYTE_GITLAB_URL",
	"githubApiUrl":     "ORBYTE_GITHUB_API_URL",
}

// DefaultMaxAgents is the agent limit when nothing is set.
const DefaultMaxAgents = 6

// Store reads and writes settings.json. It is safe for concurrent use.
type Store struct {
	path   string
	lookup func(string) (string, bool)
	mu     sync.RWMutex
	f      File
}

// Open loads path; a missing file is an empty one.
func Open(path string) (*Store, error) {
	st := &Store{path: path, lookup: os.LookupEnv}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &st.f); err != nil {
		return nil, fmt.Errorf("settings: %s: %w", path, err)
	}
	return st, nil
}

// WithEnv replaces the environment lookup (for tests).
func (st *Store) WithEnv(lookup func(string) (string, bool)) *Store {
	st.lookup = lookup
	return st
}

// File returns a copy of what is saved.
func (st *Store) File() File {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.f.clone()
}

func (f File) clone() File {
	out := f
	if f.MaxAgents != nil {
		v := *f.MaxAgents
		out.MaxAgents = &v
	}
	if f.AutoReview != nil {
		v := *f.AutoReview
		out.AutoReview = &v
	}
	if f.CoreAutostart != nil {
		v := *f.CoreAutostart
		out.CoreAutostart = &v
	}
	out.Models = map[string]string{}
	for k, v := range f.Models {
		out.Models[k] = v
	}
	out.Repos = map[string]Repo{}
	for k, v := range f.Repos {
		out.Repos[k] = v
	}
	return out
}

// Save replaces the file after checking it, atomically and readable only by you.
func (st *Store) Save(f File) error {
	if err := f.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o700); err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, st.path); err != nil {
		return err
	}
	st.mu.Lock()
	st.f = f.clone()
	st.mu.Unlock()
	return nil
}

// Validate rejects values ORBYTE could not use.
func (f File) Validate() error {
	if f.MaxAgents != nil && (*f.MaxAgents < 0 || *f.MaxAgents > 100) {
		return fmt.Errorf("agent limit must be between 0 (no limit) and 100")
	}
	for role, m := range f.Models {
		if !validRole(role) {
			return fmt.Errorf("unknown role %q for a model", role)
		}
		if err := validModel(m); err != nil {
			return err
		}
	}
	for _, u := range []string{f.Jira.URL, f.GitLabURL, f.GitHubAPIURL} {
		if u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return fmt.Errorf("%q must start with https://", u)
		}
	}
	for path, r := range f.Repos {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("repository %q must be an absolute path", path)
		}
		if strings.ContainsAny(r.BaseBranch, " \t\n~^:?*[\\") || strings.HasPrefix(r.BaseBranch, "-") {
			return fmt.Errorf("%q is not a branch name", r.BaseBranch)
		}
	}
	return nil
}

func validRole(r string) bool {
	for _, x := range Roles {
		if r == x {
			return true
		}
	}
	return false
}

// validModel matches the launch check: an alias or an id, never a flag.
func validModel(m string) error {
	if m == "" {
		return nil
	}
	if len(m) > 64 || m[0] == '-' {
		return fmt.Errorf("invalid model %q", m)
	}
	for _, r := range m {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-[]", r)) {
			return fmt.Errorf("invalid model %q", m)
		}
	}
	return nil
}

// FromShell reports whether a setting is set in the environment, and the
// variable's name.
func (st *Store) FromShell(key string) (string, bool) {
	name := Env[key]
	if name == "" {
		return "", false
	}
	v, ok := st.lookup(name)
	if !ok || strings.TrimSpace(v) == "" {
		return name, false
	}
	return name, true
}

func (st *Store) env(key string) (string, bool) {
	name := Env[key]
	if name == "" {
		return "", false
	}
	v, ok := st.lookup(name)
	v = strings.TrimSpace(v)
	return v, ok && v != ""
}

// MaxAgents is the running-agent limit (0 = none).
func (st *Store) MaxAgents() int {
	if v, ok := st.env("maxAgents"); ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	f := st.File()
	if f.MaxAgents != nil {
		return *f.MaxAgents
	}
	return DefaultMaxAgents
}

// Model is the default model for a role: the role's own setting, else the
// every-role one, else "" (Claude Code's default).
func (st *Store) Model(role string) string {
	f := st.File()
	if role != "" {
		if v, ok := st.env("model." + role); ok {
			return v
		}
		if v := f.Models[role]; v != "" {
			return v
		}
	}
	if v, ok := st.env("model"); ok {
		return v
	}
	return f.Models[""]
}

// AutoReview reports whether a Review agent starts when a Dev agent opens a PR.
func (st *Store) AutoReview() bool {
	if v, ok := st.env("autoReview"); ok {
		return v == "1" || strings.EqualFold(v, "true")
	}
	f := st.File()
	return f.AutoReview != nil && *f.AutoReview
}

// CoreAutostart reports whether Core starts with the daemon.
func (st *Store) CoreAutostart() bool {
	if v, ok := st.env("coreAutostart"); ok {
		return v == "1" || strings.EqualFold(v, "true")
	}
	f := st.File()
	return f.CoreAutostart != nil && *f.CoreAutostart
}

// Repo returns the preferences for a repository path.
func (st *Store) Repo(path string) Repo {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.f.Repos[filepath.Clean(path)]
}

// Value returns a text setting's effective value: the shell's, else the
// file's, else def.
func (st *Store) Value(key, def string) string {
	if v, ok := st.env(key); ok {
		return v
	}
	f := st.File()
	var v string
	switch key {
	case "jira.url":
		v = f.Jira.URL
	case "jira.email":
		v = f.Jira.Email
	case "jira.jql":
		v = f.Jira.JQL
	case "jira.startStatus":
		v = f.Jira.StartStatus
	case "gitlabUrl":
		v = f.GitLabURL
	case "githubApiUrl":
		v = f.GitHubAPIURL
	}
	if v == "" {
		return def
	}
	return v
}

// ShellKeys lists the settings currently set in the shell, sorted.
func (st *Store) ShellKeys() []string {
	var out []string
	for k := range Env {
		if _, ok := st.FromShell(k); ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
