// Package settings holds the preferences you change from Orbyte's Settings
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
	"net"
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
	MaxAgents *int              `json:"maxAgents,omitempty"`
	Models    map[string]string `json:"models,omitempty"` // "" = every role; dev, qa, review, core
	// Agents picks the coding agent per worker role (dev, qa, review):
	// "claude" (the default) or "codex". Core always runs on Claude Code.
	Agents map[string]string `json:"agents,omitempty"`
	// CodexModel is the model Codex agents start with ("" = Codex's default).
	CodexModel string `json:"codexModel,omitempty"`
	// PermissionMode is the mode Claude Code workers start in: default
	// (asks you), acceptEdits, auto (Claude decides, with safeguards) or
	// plan. "" keeps Claude Code's own starting mode.
	PermissionMode string `json:"permissionMode,omitempty"`
	AutoReview     *bool  `json:"autoReview,omitempty"`
	CoreAutostart  *bool  `json:"coreAutostart,omitempty"`
	// CoreLive types crew updates into Core's chat as they happen. Off: Core
	// gets what changed with your next message to it.
	CoreLive *bool `json:"coreLive,omitempty"`
	// SignOff makes a finished Dev agent's changes wait for your approval
	// before QA or Review (on unless set to false).
	SignOff *bool `json:"signOff,omitempty"`
	// WrapUp stops a Dev agent and its QA and Review agents once its pull
	// request is merged, and removes a clean worktree (on unless false).
	WrapUp *bool `json:"wrapUp,omitempty"`
	// AutoResume lets agents carry on by themselves after a usage limit
	// resets, and after a restart of the computer cut them off.
	AutoResume *bool `json:"autoResume,omitempty"`
	// UpdateCheck looks for new Orbyte releases (on unless false).
	UpdateCheck  *bool           `json:"updateCheck,omitempty"`
	Jira         Jira            `json:"jira,omitempty"`
	GitLabURL    string          `json:"gitlabUrl,omitempty"`
	GitHubAPIURL string          `json:"githubApiUrl,omitempty"`
	Repos        map[string]Repo `json:"repos,omitempty"`
	Notify       Notify          `json:"notify,omitempty"`
	Remote       Remote          `json:"remote,omitempty"`
}

// Notify says how Orbyte tells you something needs you. The ntfy topic URL
// is a secret (anyone who knows it can read it), so it stays in the shell:
// ORBYTE_NTFY_URL.
type Notify struct {
	Desktop *bool `json:"desktop,omitempty"` // macOS / Linux notifications
}

// Remote is the phone listener: an address on your private network (a
// Tailscale address, say). Empty: off.
type Remote struct {
	Addr string `json:"addr,omitempty"`
	// URL is how phones reach it when that is not http://Addr: the HTTPS
	// address Tailscale Serve gives it (https://mac.tailnet.ts.net), say.
	URL string `json:"url,omitempty"`
}

// Jira connection details that are not secret. The API token stays in the
// shell (ORBYTE_JIRA_TOKEN).
type Jira struct {
	URL         string `json:"url,omitempty"`
	Email       string `json:"email,omitempty"`
	JQL         string `json:"jql,omitempty"`
	StartStatus string `json:"startStatus,omitempty"`
	// AutoPlan sends new tickets matching JQL to Core to plan.
	AutoPlan *bool `json:"autoPlan,omitempty"`
	// ReviewStatus: where a ticket moves when its PR/MR opens ("In Review").
	ReviewStatus string `json:"reviewStatus,omitempty"`
	// DoneStatus: where a ticket moves when its PR/MR is merged ("Done").
	DoneStatus string `json:"doneStatus,omitempty"`
	// Sync keeps Jira and the crew in step: Orbyte comments plans, sign-offs
	// and merges on tickets, and passes people's ticket comments and edits on
	// to the agent doing the work. On unless set to false.
	Sync *bool `json:"sync,omitempty"`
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
	"maxAgents":         "ORBYTE_MAX_AGENTS",
	"model":             "ORBYTE_MODEL",
	"model.dev":         "ORBYTE_MODEL_DEV",
	"model.qa":          "ORBYTE_MODEL_QA",
	"model.review":      "ORBYTE_MODEL_REVIEW",
	"model.core":        "ORBYTE_MODEL_CORE",
	"agent.dev":         "ORBYTE_AGENT_DEV",
	"agent.qa":          "ORBYTE_AGENT_QA",
	"agent.review":      "ORBYTE_AGENT_REVIEW",
	"codexModel":        "ORBYTE_CODEX_MODEL",
	"permissionMode":    "ORBYTE_PERMISSION_MODE",
	"autoReview":        "ORBYTE_AUTO_REVIEW",
	"coreAutostart":     "ORBYTE_CORE",
	"coreLive":          "ORBYTE_CORE_LIVE",
	"signOff":           "ORBYTE_SIGN_OFF",
	"wrapUp":            "ORBYTE_WRAP_UP",
	"autoResume":        "ORBYTE_AUTO_RESUME",
	"updateCheck":       "ORBYTE_UPDATE_CHECK",
	"jira.url":          "ORBYTE_JIRA_URL",
	"jira.email":        "ORBYTE_JIRA_EMAIL",
	"jira.jql":          "ORBYTE_JIRA_JQL",
	"jira.startStatus":  "ORBYTE_JIRA_START_STATUS",
	"jira.autoPlan":     "ORBYTE_JIRA_AUTO_PLAN",
	"jira.reviewStatus": "ORBYTE_JIRA_REVIEW_STATUS",
	"jira.doneStatus":   "ORBYTE_JIRA_DONE_STATUS",
	"jira.sync":         "ORBYTE_JIRA_SYNC",
	"notify.desktop":    "ORBYTE_NOTIFY_DESKTOP",
	"remote.addr":       "ORBYTE_REMOTE_ADDR",
	"remote.url":        "ORBYTE_PHONE_URL",
	"gitlabUrl":         "ORBYTE_GITLAB_URL",
	"githubApiUrl":      "ORBYTE_GITHUB_API_URL",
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
	if f.CoreLive != nil {
		v := *f.CoreLive
		out.CoreLive = &v
	}
	if f.SignOff != nil {
		v := *f.SignOff
		out.SignOff = &v
	}
	if f.UpdateCheck != nil {
		v := *f.UpdateCheck
		out.UpdateCheck = &v
	}
	if f.Jira.Sync != nil {
		v := *f.Jira.Sync
		out.Jira.Sync = &v
	}
	if f.Jira.AutoPlan != nil {
		v := *f.Jira.AutoPlan
		out.Jira.AutoPlan = &v
	}
	if f.Notify.Desktop != nil {
		v := *f.Notify.Desktop
		out.Notify.Desktop = &v
	}
	out.Models = map[string]string{}
	for k, v := range f.Models {
		out.Models[k] = v
	}
	out.Agents = map[string]string{}
	for k, v := range f.Agents {
		out.Agents[k] = v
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

// Validate rejects values Orbyte could not use.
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
	for role, a := range f.Agents {
		if role != "dev" && role != "qa" && role != "review" {
			return fmt.Errorf("the coding agent can be chosen for dev, qa and review, not %q", role)
		}
		if a != "" && a != "claude" && a != "codex" {
			return fmt.Errorf("unknown coding agent %q (claude or codex)", a)
		}
	}
	if err := validModel(f.CodexModel); err != nil {
		return err
	}
	switch f.PermissionMode {
	case "", "default", "acceptEdits", "auto", "plan":
	default:
		return fmt.Errorf("unknown permission mode %q (default, acceptEdits, auto or plan)", f.PermissionMode)
	}
	if a := f.Remote.Addr; a != "" {
		host, port, err := net.SplitHostPort(a)
		if err != nil || port == "" {
			return fmt.Errorf("phone address %q must be host:port, such as 100.64.0.5:7734", a)
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
			return fmt.Errorf("phone address %q would listen on every network; use your Tailscale or LAN address", a)
		}
	}
	for _, u := range []string{f.Jira.URL, f.GitLabURL, f.GitHubAPIURL, f.Remote.URL} {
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

// Agent is the coding agent for a worker role: "claude" or "codex". Core
// always runs on Claude Code.
func (st *Store) Agent(role string) string {
	if role != "dev" && role != "qa" && role != "review" {
		return "claude"
	}
	v, ok := st.env("agent." + role)
	if !ok {
		v = st.File().Agents[role]
	}
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "codex", "antigravity", "gemini", "opencode", "copilot", "grok":
		return v
	}
	return "claude"
}

// PermissionMode is the mode Claude Code workers start in ("" = Claude's own).
func (st *Store) PermissionMode() string {
	v, ok := st.env("permissionMode")
	if !ok {
		v = st.File().PermissionMode
	}
	switch v {
	case "default", "acceptEdits", "auto", "plan":
		return v
	}
	return ""
}

// CodexModel is the model Codex agents start with ("" = Codex's default).
func (st *Store) CodexModel() string {
	if v, ok := st.env("codexModel"); ok && validModel(v) == nil {
		return v
	}
	return st.File().CodexModel
}

// AutoReview reports whether a Review agent starts when a Dev agent opens a PR.
func (st *Store) AutoReview() bool {
	if v, ok := st.env("autoReview"); ok {
		return v == "1" || strings.EqualFold(v, "true")
	}
	f := st.File()
	return f.AutoReview != nil && *f.AutoReview
}

// JiraAutoPlan reports whether new Jira tickets go to Core to plan.
func (st *Store) JiraAutoPlan() bool {
	if v, ok := st.env("jira.autoPlan"); ok {
		return v == "1" || strings.EqualFold(v, "true")
	}
	f := st.File()
	return f.Jira.AutoPlan != nil && *f.Jira.AutoPlan
}

// JiraSync reports whether Orbyte keeps Jira tickets and the crew in step
// (on by default).
func (st *Store) JiraSync() bool {
	if v, ok := st.env("jira.sync"); ok {
		return !(v == "0" || strings.EqualFold(v, "false"))
	}
	f := st.File()
	return f.Jira.Sync == nil || *f.Jira.Sync
}

// UpdateCheck reports whether Orbyte looks for new releases (on by default).
func (st *Store) UpdateCheck() bool {
	if v, ok := st.env("updateCheck"); ok {
		return !(v == "0" || strings.EqualFold(v, "false"))
	}
	f := st.File()
	return f.UpdateCheck == nil || *f.UpdateCheck
}

// NotifyDesktop reports whether Orbyte shows desktop notifications (on by default).
func (st *Store) NotifyDesktop() bool {
	if v, ok := st.env("notify.desktop"); ok {
		return v == "1" || strings.EqualFold(v, "true")
	}
	f := st.File()
	return f.Notify.Desktop == nil || *f.Notify.Desktop
}

// CoreAutostart reports whether Core starts with the daemon.
func (st *Store) CoreAutostart() bool {
	if v, ok := st.env("coreAutostart"); ok {
		return v == "1" || strings.EqualFold(v, "true")
	}
	f := st.File()
	return f.CoreAutostart != nil && *f.CoreAutostart
}

// CoreLive reports whether Core hears crew updates as they happen, so it
// follows its agents without being asked (on by default; off: they come
// with your next message to Core).
func (st *Store) CoreLive() bool {
	if v, ok := st.env("coreLive"); ok {
		return v == "1" || strings.EqualFold(v, "true")
	}
	f := st.File()
	return f.CoreLive == nil || *f.CoreLive
}

// WrapUp reports whether agents are wrapped up when their PR merges (on by
// default).
func (st *Store) WrapUp() bool {
	if v, ok := st.env("wrapUp"); ok {
		return !(v == "0" || strings.EqualFold(v, "false"))
	}
	f := st.File()
	return f.WrapUp == nil || *f.WrapUp
}

// AutoResume reports whether agents carry on by themselves after a usage
// limit resets or a restart cut them off (on by default).
func (st *Store) AutoResume() bool {
	if v, ok := st.env("autoResume"); ok {
		return !(v == "0" || strings.EqualFold(v, "false"))
	}
	f := st.File()
	return f.AutoResume == nil || *f.AutoResume
}

// SignOff reports whether a finished Dev's changes wait for your approval
// before QA or Review (on by default).
func (st *Store) SignOff() bool {
	if v, ok := st.env("signOff"); ok {
		return v == "1" || strings.EqualFold(v, "true")
	}
	f := st.File()
	return f.SignOff == nil || *f.SignOff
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
	case "jira.reviewStatus":
		v = f.Jira.ReviewStatus
	case "jira.doneStatus":
		v = f.Jira.DoneStatus
	case "gitlabUrl":
		v = f.GitLabURL
	case "githubApiUrl":
		v = f.GitHubAPIURL
	case "remote.addr":
		v = f.Remote.Addr
	case "remote.url":
		v = f.Remote.URL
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
