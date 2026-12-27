// Package codex is Orbyte's adapter for OpenAI's Codex CLI: how to launch it
// in an agent's worktree, the role prompt it gets, the hooks that report its
// activity, and the folder trust it needs to start without a prompt.
//
// Codex reports what it does through the same lifecycle hooks Claude Code
// has (SessionStart, UserPromptSubmit, PreToolUse, PermissionRequest,
// PostToolUse, Stop, SessionEnd), with the same JSON on stdin. Orbyte passes
// its hooks on the command line (-c hooks.<Event>=...), so nothing is written
// into your repository or your Codex config besides the worktree's trust.
package codex

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/sys"
)

// Home is Codex's own folder: $CODEX_HOME, else ~/.codex. Its sessions/
// folder holds the transcripts ("rollouts") Orbyte reads usage from.
func Home() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// Adapter builds commands for the Codex CLI. Command defaults to "codex";
// ORBYTE_CODEX_CMD overrides it and ORBYTE_CODEX_ARGS adds flags.
type Adapter struct {
	Command   []string
	ExtraArgs []string
	// OrbyteBin is the absolute path of the orbyte binary the hooks call.
	OrbyteBin string
}

// New reads ORBYTE_CODEX_CMD and ORBYTE_CODEX_ARGS (both space separated).
func New(orbyteBin string) Adapter {
	a := Adapter{Command: []string{"codex"}, OrbyteBin: orbyteBin}
	if c := strings.Fields(os.Getenv("ORBYTE_CODEX_CMD")); len(c) > 0 {
		a.Command = c
	}
	a.ExtraArgs = strings.Fields(os.Getenv("ORBYTE_CODEX_ARGS"))
	return a
}

// hookEvents maps Codex hook events to the event names Orbyte receives (the
// same names Claude Code's hooks report).
var hookEvents = []struct{ Event, Name string }{
	{"SessionStart", "session-start"},
	{"UserPromptSubmit", "user-prompt-submit"},
	{"PreToolUse", "pre-tool-use"},
	{"PostToolUse", "post-tool-use"},
	{"PermissionRequest", "permission-request"},
	{"Stop", "stop"},
	{"SessionEnd", "session-end"},
}

// HookArgs returns the -c overrides that register Orbyte's hooks for this
// run only. Hooks given this way are not saved anywhere, so Codex would ask
// you to review them every time: the caller adds --dangerously-bypass-hook-trust
// when the worktree brings no hooks of its own (see RepoHasHooks).
func (a Adapter) HookArgs() []string {
	if a.OrbyteBin == "" {
		return nil
	}
	quoted := "'" + strings.ReplaceAll(a.OrbyteBin, "'", `'"'"'`) + "'"
	if runtime.GOOS == "windows" {
		quoted = filepath.FromSlash(sys.ShellPath(a.OrbyteBin)) // one word for cmd and PowerShell
	}
	var out []string
	for _, h := range hookEvents {
		cmd := quoted + " hooks codex " + h.Name
		out = append(out, "-c", fmt.Sprintf("hooks.%s=[{hooks=[{type=%s,command=%s,timeout=10}]}]", h.Event, tomlString("command"), tomlString(cmd)))
	}
	return out
}

// RepoHasHooks reports whether the worktree carries Codex hooks of its own
// (.codex/hooks.json, or [hooks] in .codex/config.toml). Orbyte then leaves
// Codex's hook review on, so those hooks never run without your say-so; the
// cost is that Orbyte's own hooks also wait for review (/hooks in Codex).
func RepoHasHooks(worktree string) bool {
	if _, err := os.Stat(filepath.Join(worktree, ".codex", "hooks.json")); err == nil {
		return true
	}
	raw, err := os.ReadFile(filepath.Join(worktree, ".codex", "config.toml"))
	return err == nil && regexp.MustCompile(`(?m)^\s*\[\[?\s*hooks\b`).Match(raw)
}

// LaunchConfig is what the adapter needs to build a launch command.
type LaunchConfig struct {
	Name   string
	Role   domain.Role
	Prompt string
	Model  string
	// Continue reopens the worktree's last Codex conversation (codex resume
	// --last only looks at conversations started in this folder).
	Continue bool
	// TrustHooks adds --dangerously-bypass-hook-trust, which lets Orbyte's own
	// hooks run without a review prompt. Only set it when RepoHasHooks is
	// false, so no hook from the repository runs unreviewed.
	TrustHooks bool
}

// LaunchCommand returns the argv run inside the session's tmux pane.
func (a Adapter) LaunchCommand(cfg LaunchConfig) []string {
	argv := append([]string{}, a.Command...)
	if cfg.Continue {
		argv = append(argv, "resume", "--last")
	}
	argv = append(argv, a.ExtraArgs...)
	argv = append(argv, "-c", "developer_instructions="+tomlString(RolePrompt(cfg.Name, cfg.Role)))
	argv = append(argv, a.HookArgs()...)
	if cfg.TrustHooks {
		argv = append(argv, "--dangerously-bypass-hook-trust")
	}
	if cfg.Model != "" && cfg.Model != "default" && claudecode.ValidModel(cfg.Model) == nil {
		argv = append(argv, "--model", cfg.Model)
	}
	if !cfg.Continue && strings.TrimSpace(cfg.Prompt) != "" {
		argv = append(argv, cfg.Prompt)
	}
	return argv
}

// RolePrompt is the Claude Code role prompt; the crew works the same way
// whichever agent does the job.
func RolePrompt(name string, role domain.Role) string {
	return strings.Replace(claudecode.RolePrompt(name, role), "You work in your own git worktree", "You are running in the Codex CLI. You work in your own git worktree", 1)
}

// tomlString quotes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// TrustFolder records in Codex's config.toml that dir is trusted, as
// choosing "Trust and continue" would, so an agent Orbyte starts there does
// not wait at that prompt. It only appends a [projects."<dir>"] table when
// the folder has none; nothing else in the file changes. If Codex has never
// run (no config folder), nothing is written: it asks you to sign in first.
func TrustFolder(home, dir string) error {
	if home == "" || dir == "" {
		return nil
	}
	if _, err := os.Stat(home); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	path := filepath.Join(home, "config.toml")
	dirs := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		dirs = append(dirs, real)
	}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	text := string(raw)
	add := ""
	for _, d := range dirs {
		header := "[projects." + tomlString(d) + "]"
		if strings.Contains(text, header) {
			continue
		}
		add += "\n" + header + "\ntrust_level = \"trusted\"\n"
	}
	if add == "" {
		return nil
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		add = "\n" + add
	}
	tmp := fmt.Sprintf("%s.orbyte-%d", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, []byte(text+add), mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
