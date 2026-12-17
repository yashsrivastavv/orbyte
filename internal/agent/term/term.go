// Package term is Orbyte's adapter for coding agents it follows from their
// terminal: Google's Antigravity CLI (agy, which replaced Gemini CLI),
// Gemini CLI, OpenCode, GitHub Copilot CLI and xAI's Grok Build.
//
// They are started bare in the agent's worktree, the way you would start
// them, and Orbyte types the agent's first message (its role, then the task)
// once the CLI is up, so nothing depends on flags that differ between them
// and change between versions. Gemini CLI takes it on the command line
// instead (-i, "execute prompt and continue in interactive mode"). Whether
// the agent is working, finished or asking is read from its screen.
package term

import (
	"os"
	"os/exec"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// Spec describes one CLI.
type Spec struct {
	ID    string   // domain.AgentOpenCode …
	Label string   // "OpenCode"
	Bins  []string // commands to look for, in order ("agy")
	// PromptFlag passes the first message on the command line ("-i");
	// empty: Orbyte types it once the CLI is ready.
	PromptFlag string
	// Continue reopens the folder's last conversation (Restart).
	Continue []string
	// Install says how to get it, for Settings and errors.
	Install string
	// Needs says what account it takes, so nobody is surprised.
	Needs string
}

// Specs lists the CLIs, in the order Settings shows them.
var Specs = []Spec{
	{ID: domain.AgentAntigravity, Label: "Antigravity CLI", Bins: []string{"agy"},
		Install: "curl -fsSL https://antigravity.google/cli/install.sh | bash", Needs: "a Google account"},
	{ID: domain.AgentGemini, Label: "Gemini CLI", Bins: []string{"gemini"}, PromptFlag: "-i", Continue: []string{"--resume", "latest"},
		Install: "npm install -g @google/gemini-cli (Google has moved it to the Antigravity CLI)", Needs: "a Google account or Gemini API key"},
	{ID: domain.AgentOpenCode, Label: "OpenCode", Bins: []string{"opencode"}, Continue: []string{"--continue"},
		Install: "curl -fsSL https://opencode.ai/install | bash", Needs: "a model provider you sign in to in OpenCode"},
	{ID: domain.AgentCopilot, Label: "GitHub Copilot CLI", Bins: []string{"copilot"},
		Install: "npm install -g @github/copilot", Needs: "a GitHub Copilot plan"},
	{ID: domain.AgentGrok, Label: "Grok Build", Bins: []string{"grok"},
		Install: "curl -fsSL https://x.ai/cli/install.sh | bash", Needs: "SuperGrok or X Premium+"},
}

// For returns the spec of agent, if it is a terminal agent.
func For(agent string) (Spec, bool) {
	for _, s := range Specs {
		if s.ID == agent {
			return s, true
		}
	}
	return Spec{}, false
}

// envName is ORBYTE_<ID>_CMD: a command (space separated) used instead.
func envName(id string) string { return "ORBYTE_" + strings.ToUpper(id) + "_CMD" }

// Command is the argv prefix that runs the CLI: ORBYTE_<ID>_CMD if set,
// else the first of its commands found on PATH (else the first, so the
// error names it).
func (s Spec) Command() []string {
	if c := strings.Fields(os.Getenv(envName(s.ID))); len(c) > 0 {
		return c
	}
	for _, b := range s.Bins {
		if p, err := exec.LookPath(b); err == nil {
			return []string{p}
		}
	}
	return []string{s.Bins[0]}
}

// Found reports whether the CLI is installed (or ORBYTE_<ID>_CMD is set).
func (s Spec) Found() bool {
	if os.Getenv(envName(s.ID)) != "" {
		return true
	}
	for _, b := range s.Bins {
		if _, err := exec.LookPath(b); err == nil {
			return true
		}
	}
	return false
}

// LaunchConfig is what a launch needs.
type LaunchConfig struct {
	Name     string
	Role     domain.Role
	Prompt   string
	Continue bool
}

// Launch returns the argv for the tmux pane, and the first message Orbyte
// should type once the CLI is ready ("" when it went on the command line,
// or when continuing).
func (s Spec) Launch(cfg LaunchConfig) (argv []string, first string) {
	argv = append([]string{}, s.Command()...)
	if cfg.Continue {
		return append(argv, s.Continue...), ""
	}
	msg := FirstMessage(s.Label, cfg.Name, cfg.Role, cfg.Prompt)
	if s.PromptFlag != "" {
		return append(argv, s.PromptFlag, msg), ""
	}
	return argv, msg
}

// FirstMessage is the agent's role, as Claude Code agents get it in their
// system prompt, followed by its task: these CLIs take no system prompt
// from the command line, so the role comes first in the conversation.
func FirstMessage(label, name string, role domain.Role, task string) string {
	r := strings.Replace(claudecode.RolePrompt(name, role), "You work in your own git worktree", "You are running in "+label+". You work in your own git worktree", 1)
	task = strings.TrimSpace(task)
	if task == "" {
		return r + "\n\nWait for your first task."
	}
	return r + "\n\nYour task:\n" + task
}
