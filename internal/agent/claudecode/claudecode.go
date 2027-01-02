// Package claudecode is Orbyte's adapter for Claude Code: how to launch it,
// what role prompt to give it, and which hooks report its activity.
package claudecode

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// SettingsFile is written inside each worktree and excluded from git.
const SettingsFile = ".claude/settings.local.json"

// LaunchConfig is what the adapter needs to build a launch command.
type LaunchConfig struct {
	Name   string
	Role   domain.Role
	Prompt string
	// Model is passed as --model, which applies to this session only and
	// never changes the user's own Claude Code default. Empty: Claude's default.
	Model string
	// Continue resumes the worktree's last conversation instead of starting
	// a new one (used to switch a running agent's model).
	Continue bool
	// Say, with Continue, is sent into the conversation once it is open (to
	// carry on with a task that was cut off).
	Say string
	// Resume reopens one earlier conversation by its Claude Code session id
	// and, with Prompt, sends Prompt into it (used to bring Core back with
	// what it knew).
	Resume string
	// Mode is Claude Code's permission mode for this session: default,
	// acceptEdits, auto, plan. Empty leaves Claude's own starting mode.
	Mode string
}

// Modes Orbyte can start Claude Code in. auto lets Claude decide on
// permissions with its safeguards, where your account offers it.
var Modes = map[string]bool{"default": true, "acceptEdits": true, "auto": true, "plan": true}

// resumeID is the shape of a Claude Code session id (a transcript's file name).
var resumeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{7,63}$`)

// ValidModel accepts an alias (opus, sonnet, haiku, fable, default, ...) or a
// full model id. It can never look like a flag.
func ValidModel(m string) error {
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

// Adapter builds commands for Claude Code. Command defaults to "claude";
// tests and power users can override it with ORBYTE_AGENT_CMD.
type Adapter struct {
	Command   []string
	ExtraArgs []string
	// RolePrompt adds --append-system-prompt; only valid for the real CLI.
	RolePrompt bool
	// StatusLine, when set, is the status line command given to the agent
	// (orbyte statusline), which saves the plan's usage limits for Orbyte.
	StatusLine string
}

// New reads ORBYTE_AGENT_CMD and ORBYTE_CLAUDE_ARGS (both space separated).
func New() Adapter {
	a := Adapter{Command: []string{"claude"}, RolePrompt: true}
	if c := strings.Fields(os.Getenv("ORBYTE_AGENT_CMD")); len(c) > 0 {
		a.Command, a.RolePrompt = c, false
	}
	a.ExtraArgs = strings.Fields(os.Getenv("ORBYTE_CLAUDE_ARGS"))
	return a
}

// LaunchCommand returns the argv run inside the session's tmux pane.
func (a Adapter) LaunchCommand(cfg LaunchConfig) []string {
	argv := append([]string{}, a.Command...)
	argv = append(argv, a.ExtraArgs...)
	if a.RolePrompt {
		argv = append(argv, "--append-system-prompt", RolePrompt(cfg.Name, cfg.Role))
		if a.StatusLine != "" && !slices.Contains(a.ExtraArgs, "--settings") {
			js, _ := json.Marshal(map[string]any{"statusLine": map[string]any{"type": "command", "command": a.StatusLine, "padding": 0}})
			argv = append(argv, "--settings", string(js))
		}
	}
	if cfg.Model != "" && cfg.Model != "default" && ValidModel(cfg.Model) == nil {
		argv = append(argv, "--model", cfg.Model)
	}
	if Modes[cfg.Mode] {
		argv = append(argv, "--permission-mode", cfg.Mode)
	}
	if cfg.Continue {
		argv = append(argv, "--continue")
		if strings.TrimSpace(cfg.Say) != "" {
			argv = append(argv, cfg.Say)
		}
		return argv
	}
	if cfg.Resume != "" && resumeID.MatchString(cfg.Resume) {
		argv = append(argv, "--resume", cfg.Resume)
	}
	if strings.TrimSpace(cfg.Prompt) != "" {
		argv = append(argv, cfg.Prompt)
	}
	return argv
}

// RolePrompt tells the agent who it is on the crew and what its job covers.
func RolePrompt(name string, role domain.Role) string {
	base := fmt.Sprintf("You are %s, the %s agent on an Orbyte crew. You work in your own git worktree on your own branch. ", name, role.Label())
	switch role {
	case domain.RoleQA:
		return base + "Your job is quality: write and run tests that prove the change works, including edge cases. Do not rewrite product code yourself; when something fails, report the failing test, the command and the output clearly so the Dev agent can fix it."
	case domain.RoleReview:
		return base + "Your job is code review: read the diff, look for bugs, missing tests and risky changes, and write specific, actionable findings. Do not change, commit or push code. Post your findings on the Dev agent's pull request with `orbyte pr comment` as your task describes."
	case domain.RoleCore:
		return base + "You coordinate the crew. Do not write code yourself; break work into tasks and hand them to Dev, QA and Review agents."
	default:
		return base + "Your job is implementation: make the change, add or update tests, run them, and commit with clear messages. When the work is done and the tests pass, run `orbyte pr open` to push your branch and open the pull request (or merge request). If Orbyte later sends you a CI failure, fix it, commit and push; the PR updates by itself. Orbyte sends you each comment on your PR as it is posted, with the gh or glab commands for its thread. Address each relevant thread, push the fix, reply inside the thread, and mark every thread you fixed as resolved. Leave a question's thread open for the person who asked."
	}
}

// hookEvents maps Claude Code hook events to the event names Orbyte receives.
var hookEvents = []struct {
	Event, Name string
	Matcher     bool
}{
	{"SessionStart", "session-start", false},
	{"UserPromptSubmit", "user-prompt-submit", false},
	{"PreToolUse", "pre-tool-use", true},
	{"PostToolUse", "post-tool-use", true},
	{"PermissionRequest", "permission-request", true},
	{"Notification", "notification", false},
	{"Stop", "stop", false},
	// The turn ended in an error (a usage limit, a sign-in that expired):
	// Stop does not fire for it.
	{"StopFailure", "stop-failure", false},
	{"SessionEnd", "session-end", false},
}

// HookCommandMarker identifies hook entries Orbyte owns, so reinstalling
// replaces them and leaves the user's own hooks untouched.
const HookCommandMarker = " hooks claude-code "

type hookCmd struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

// hookFor is the hook that reports event. On Windows it has no shell line:
// Claude Code may run those in Git Bash or in PowerShell, which quote paths
// differently, so it starts the program itself, with its arguments apart.
func hookFor(goos, orbyteBin, event string) hookCmd {
	if goos == "windows" {
		return hookCmd{Type: "command", Command: orbyteBin, Args: append(strings.Fields(HookCommandMarker), event)}
	}
	quoted := "'" + strings.ReplaceAll(orbyteBin, "'", `'"'"'`) + "'"
	return hookCmd{Type: "command", Command: quoted + HookCommandMarker + event}
}

// NoStopFailure is set when the installed Claude Code is older than its
// StopFailure hook: a hook name it does not know could make it refuse the
// settings file. Limits are then found on the agent's screen only.
var NoStopFailure atomic.Bool

// StopFailureSince is the Claude Code version that has the StopFailure hook.
const StopFailureSince = "2.1.78"

// InstallHooks merges Orbyte's hooks into <worktree>/.claude/settings.local.json.
// orbyteBin is the absolute path of the orbyte binary the hooks call.
func InstallHooks(worktree, orbyteBin string) error {
	path := filepath.Join(worktree, SettingsFile)
	settings := map[string]any{}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(raw, &settings); err != nil {
			return fmt.Errorf("claudecode: %s is not valid JSON: %w", path, err)
		}
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, h := range hookEvents {
		if h.Event == "StopFailure" && NoStopFailure.Load() {
			continue
		}
		var kept []any
		if list, ok := hooks[h.Event].([]any); ok {
			for _, entry := range list {
				if !ownsEntry(entry) {
					kept = append(kept, entry)
				}
			}
		}
		entry := map[string]any{"hooks": []hookCmd{hookFor(runtime.GOOS, orbyteBin, h.Name)}}
		if h.Matcher {
			entry["matcher"] = "*"
		}
		hooks[h.Event] = append(kept, entry)
	}
	settings["hooks"] = hooks
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func ownsEntry(entry any) bool {
	m, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	list, _ := m["hooks"].([]any)
	for _, h := range list {
		if hm, ok := h.(map[string]any); ok {
			if c, _ := hm["command"].(string); strings.Contains(c, HookCommandMarker) {
				return true
			}
			if a, _ := hm["args"].([]any); len(a) == 3 && a[0] == "hooks" && a[1] == "claude-code" {
				return true
			}
		}
	}
	return false
}

// ActivityForEvent maps a hook event name to the activity fact it reports.
func ActivityForEvent(event string) (domain.Activity, bool) {
	switch event {
	case "session-start", "stop":
		return domain.ActivityIdle, true
	case "user-prompt-submit", "pre-tool-use", "post-tool-use":
		return domain.ActivityActive, true
	case "permission-request":
		return domain.ActivityBlocked, true
	case "notification":
		return domain.ActivityWaiting, true
	case "session-end":
		return domain.ActivityExited, true
	}
	return "", false
}

// HookDetail is what Orbyte keeps from a hook's stdin payload.
type HookDetail struct {
	NotificationType string `json:"notificationType,omitempty"`
	Message          string `json:"message,omitempty"`
	ToolName         string `json:"toolName,omitempty"`
	ToolSummary      string `json:"toolSummary,omitempty"`
	// Error and Message say why a turn failed (stop-failure): rate_limit,
	// server_error, authentication_failed, …
	Error string `json:"error,omitempty"`
	// Reason says why a session ended (session-end), e.g. prompt_input_exit
	// when someone quit it in its terminal.
	Reason string `json:"reason,omitempty"`
}

// Interpret turns a hook event into an activity fact and, when the agent
// needs a person, a one-line reason. Claude Code fires Notification both for
// real requests (permission_prompt, elicitation_dialog, agent_needs_input)
// and when it has simply finished and sat idle (idle_prompt): only the first
// kind means "needs you".
func Interpret(event string, d HookDetail) (domain.Activity, string, bool) {
	switch event {
	case "notification":
		switch d.NotificationType {
		case "permission_prompt", "elicitation_dialog", "agent_needs_input":
			return domain.ActivityWaiting, firstNonEmpty(d.Message, "Claude needs your input"), true
		case "quota_auto_resume_fired":
			return domain.ActivityActive, "", true // the limit reset and it carries on
		case "idle_prompt", "auth_success", "agent_completed":
			return domain.ActivityIdle, "", true
		case "":
			// Older Claude Code without notification_type: go by the message.
			if strings.Contains(strings.ToLower(d.Message), "waiting for your input") {
				return domain.ActivityIdle, "", true
			}
			return domain.ActivityWaiting, firstNonEmpty(d.Message, "Claude needs your input"), true
		default:
			return "", "", false // unknown kinds change nothing
		}
	case "permission-request":
		switch d.ToolName {
		case "AskUserQuestion":
			return domain.ActivityBlocked, "Has a question for you", true
		case "ExitPlanMode":
			return domain.ActivityBlocked, "Has a plan for you to approve", true
		}
		reason := "Wants permission"
		if d.ToolName != "" {
			reason = "Wants to use " + d.ToolName
		}
		if d.ToolSummary != "" {
			reason += ": " + d.ToolSummary
		}
		return domain.ActivityBlocked, reason, true
	}
	a, ok := ActivityForEvent(event)
	return a, "", ok
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// SummarizeToolInput picks the part of a tool's input a person needs to judge
// a permission request: the command, the file, the URL or the pattern.
func SummarizeToolInput(input map[string]any) string {
	for _, k := range []string{"command", "file_path", "url", "pattern", "path", "query"} {
		if v, ok := input[k].(string); ok && strings.TrimSpace(v) != "" {
			v = strings.Join(strings.Fields(v), " ")
			if len(v) > 200 {
				v = v[:200] + "…"
			}
			return v
		}
	}
	return ""
}
