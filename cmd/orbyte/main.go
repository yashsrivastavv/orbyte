// Command orbyte is Orbyte's CLI. `orbyte start` runs the daemon; every other
// command is a thin client of the daemon's loopback HTTP API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/yashsrivastavv/orbyte/internal/agent/term"
	"github.com/yashsrivastavv/orbyte/internal/secrets"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/agent/codex"
	"github.com/yashsrivastavv/orbyte/internal/client"
	"github.com/yashsrivastavv/orbyte/internal/config"
	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/limits"
	"github.com/yashsrivastavv/orbyte/internal/notify"
	"github.com/yashsrivastavv/orbyte/internal/observe"
	"github.com/yashsrivastavv/orbyte/internal/planner"
	"github.com/yashsrivastavv/orbyte/internal/runtime/ptyhost"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/scm/github"
	"github.com/yashsrivastavv/orbyte/internal/scm/gitlab"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/settings"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/sys"
	"github.com/yashsrivastavv/orbyte/internal/tracker/jira"
	"github.com/yashsrivastavv/orbyte/internal/ui"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

const usage = `Orbyte: a crew of Claude Code agents, each in its own worktree.

Usage:
  orbyte setup [--force]               one-time: check tools, sign in to Claude Code
  orbyte start                         run the daemon (foreground)
  orbyte ui                            open the mission board (http://127.0.0.1:7733) in your browser
  orbyte app                           open Orbyte in a window of its own, starting the daemon if needed
  orbyte install-app [--autostart]     Linux: add Orbyte to the app menu (--remove takes it out)
  orbyte stop                          stop the daemon (agents keep running in tmux)
  orbyte core start [--fresh]          start Core, the orchestrator you talk to (it keeps its last
                                       conversation; --fresh starts it with none)
  orbyte core "<message>"              tell Core what you want; it runs the crew
  orbyte core attach | stop            open Core's terminal, or stop Core
  orbyte peek <name> [--lines N]       print the end of an agent's terminal
  orbyte history <name> [--last N]     print an agent's conversation (task, messages, replies, tools)
  orbyte spawn [flags] "<task>"        start a crew member on a task
      --repo <path>   repository (default: current directory)
      --role <role>   dev | qa | review | core (default: dev)
      --name <name>   crew name (default: next free name for the role)
      --issue <key>   start from a Jira ticket (task text becomes extra instructions)
      --mission <key> label the session with a ticket key without fetching it
  orbyte jira ls [--jql "<query>"]     list Jira tickets ready for the crew
  orbyte review <dev> ["focus"] [--name N]
  orbyte qa <dev> ["focus"] [--name N] [--new] start a Review or QA agent on a Dev agent's branch;
                                       it sends its findings to that Dev agent
  orbyte plan start [--repo path] [--issue KEY] [--skip qa,review] [--force] ["task"]
                                       a planner reads the ticket and code and proposes tasks
  orbyte repos [--issue KEY]           the repositories Orbyte knows; with a ticket, which one it needs
  orbyte plan ls | show KEY | approve KEY | revise KEY "feedback" | skip KEY qa|review | cancel KEY
  orbyte pr open [name|id] [--draft] [--base B] [--title T]
                                       push the branch and open a PR (GitHub) or MR (GitLab);
                                       agents run it themselves with no name
  orbyte pr comments [name]            list open comments on an agent's PR/MR with their ids
  orbyte pr comment <dev> [--file F --line N | --summary] "text"
                                       leave a review comment on a Dev agent's PR/MR
  orbyte ls [--all] [--json]           list the crew (live members by default)
  orbyte rename <name|id> <new-name>   rename a crew member
  orbyte model <name|id> <model> [--force]
                                       switch an agent's model (opus, sonnet, haiku, fable, default
                                       or a model id); it restarts with its conversation kept
  orbyte send <name|id> <message...>   type a message into their terminal
  orbyte attach <name|id>              open their terminal (detach: Ctrl-b d)
  orbyte kill <name|id> [--rm-worktree]
  orbyte archive <name|id>             stop an agent if running and hide it (ls --archived lists them)
  orbyte unarchive <name|id>           bring an archived agent back to the board
  orbyte rm <name|id> [--rm-worktree]  delete an agent and its history for good (its branch stays)
  orbyte version
`

// exit codes: 2 = usage error, 1 = runtime/daemon error.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "orbyte:", err)
		var ue usageError
		if errors.As(err, &ue) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(usage)
		return nil
	}
	if len(args) == 2 && args[0] == "pty-host" { // an agent's terminal; started by the daemon
		return ptyhost.Run(args[1], os.Stdin, os.Stdout)
	}
	if len(args) == 2 && args[0] == "pty-attach" { // what orbyte attach runs
		return ptyhost.Attach(args[1])
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cmd, rest := args[0], args[1:]
	if cmd == "hooks" {
		return runHook(cfg, rest)
	}
	if cmd == "start" {
		return runStart(cfg)
	}
	if cmd == "setup" {
		return runSetup(cfg, rest)
	}
	if cmd == "app" {
		return runApp(cfg, rest)
	}
	if cmd == "install-app" {
		return runInstallApp(cfg, rest)
	}
	if cmd == "statusline" {
		return runStatusLine(cfg, os.Stdin, os.Stdout)
	}
	c := client.New(cfg.Addr, 30*time.Second)
	ctx := context.Background()
	switch cmd {
	case "stop":
		var out map[string]string
		if err := c.Shutdown(ctx, &out); err != nil {
			return err
		}
		fmt.Println("Orbyte daemon stopped. Agents keep running; start it again with: orbyte start")
		return nil
	case "ui":
		url := "http://" + cfg.Addr + "/"
		if _, err := c.Health(ctx); err != nil {
			return err
		}
		opener := "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "open"
		}
		if runtime.GOOS == "windows" {
			opener = "explorer.exe"
		}
		if err := exec.Command(opener, url).Start(); err != nil {
			fmt.Println("Open", url, "in your browser")
			return nil
		}
		fmt.Println("Opened", url)
		return nil
	case "version":
		fmt.Println("orbyte", daemon.Version)
		if h, err := c.Health(ctx); err == nil {
			fmt.Println("daemon", h["version"], "on", cfg.Addr)
		}
		return nil
	case "spawn":
		return runSpawn(ctx, c, rest)
	case "ls", "list":
		return runList(ctx, c, rest)
	case "jira":
		return runJira(ctx, c, rest)
	case "pr":
		return runPR(ctx, c, rest)
	case "plan":
		return runPlan(ctx, c, rest)
	case "repos":
		return runRepos(ctx, c, rest)
	case "core":
		return runCore(ctx, c, rest)
	case "history":
		return runHistory(ctx, c, rest)
	case "peek":
		fs := flag.NewFlagSet("peek", flag.ContinueOnError)
		lines := fs.Int("lines", 60, "how many lines from the end")
		pos, err := parseInterspersed(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return usageError{"usage: orbyte peek <name|id> [--lines N]"}
		}
		screen, err := c.Screen(ctx, pos[0])
		if err != nil {
			return err
		}
		all := strings.Split(strings.TrimRight(screen, "\n "), "\n")
		if len(all) > *lines {
			all = all[len(all)-*lines:]
		}
		fmt.Println(strings.Join(all, "\n"))
		return nil
	case "review", "qa":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		name := fs.String("name", "", "reviewer name (default: next free Review name)")
		fresh := fs.Bool("new", false, "start another agent even if one is already on this work")
		pos, err := parseInterspersed(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) == 0 {
			return usageError{`usage: orbyte ` + cmd + ` <dev> ["what to focus on"] [--name N] [--new]`}
		}
		s, err := c.Handoff(ctx, pos[0], cmd, *name, strings.Join(pos[1:], " "), *fresh)
		if err != nil {
			return err
		}
		verb := "reviewing"
		if cmd == "qa" {
			verb = "testing"
		}
		if s.Reused {
			fmt.Printf("%s (%s) was already on %s's work: asked it to look again. Use --new for another agent.\n", s.Name, s.RoleLabel, pos[0])
			return nil
		}
		fmt.Printf("%s (%s) is %s %s's work on %s\n", s.Name, s.RoleLabel, verb, pos[0], s.Branch)
		if os.Getenv("ORBYTE_SESSION_ID") == "" { // run by you, not by Core
			fmt.Printf("  watch: orbyte attach %s\n", s.Name)
		}
		return nil
	case "model":
		fs := flag.NewFlagSet("model", flag.ContinueOnError)
		force := fs.Bool("force", false, "switch even if the agent is in the middle of a step")
		pos, err := parseInterspersed(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) != 2 {
			return usageError{"usage: orbyte model <name|id> <opus|sonnet|haiku|fable|default|model-id> [--force]"}
		}
		s, err := c.SetModel(ctx, pos[0], pos[1], *force)
		if err != nil {
			return err
		}
		fmt.Printf("%s restarted on %s with its conversation kept. Your own Claude Code default is unchanged.\n", s.Name, firstNonEmpty(s.Model, "the default model"))
		return nil
	case "restart":
		fs := flag.NewFlagSet("restart", flag.ContinueOnError)
		force := fs.Bool("force", false, "restart even in the middle of a step")
		pos, err := parseInterspersed(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return usageError{"usage: orbyte restart <agent> [--force]   (Core: orbyte restart core)"}
		}
		s, err := c.Restart(ctx, pos[0], *force)
		if err != nil {
			return err
		}
		fmt.Printf("%s restarted with its conversation kept.\n", s.Name)
		return nil
	case "rename":
		if len(rest) != 2 {
			return usageError{"usage: orbyte rename <name|id> <new-name>"}
		}
		s, err := c.Rename(ctx, rest[0], rest[1])
		if err != nil {
			return err
		}
		fmt.Printf("%s is now %s (%s)\n", rest[0], s.Name, s.RoleLabel)
		return nil
	case "send":
		if len(rest) < 2 {
			return usageError{"usage: orbyte send <name|id> <message...>"}
		}
		s, err := c.Send(ctx, rest[0], strings.Join(rest[1:], " "))
		if err != nil {
			return err
		}
		fmt.Printf("sent to %s (%s)\n", s.Name, s.RoleLabel)
		return nil
	case "attach":
		if len(rest) != 1 {
			return usageError{"usage: orbyte attach <name|id>"}
		}
		s, err := c.Get(ctx, rest[0])
		if err != nil {
			return err
		}
		if len(s.Attach) == 0 {
			return fmt.Errorf("%s is no longer running", s.Name)
		}
		a := exec.Command(s.Attach[0], s.Attach[1:]...)
		a.Stdin, a.Stdout, a.Stderr = os.Stdin, os.Stdout, os.Stderr
		return a.Run()
	case "archive", "unarchive":
		if len(rest) != 1 {
			return usageError{"usage: orbyte " + cmd + " <name|id>"}
		}
		s, err := c.Archive(ctx, rest[0], cmd == "archive")
		if err != nil {
			return err
		}
		if cmd == "archive" {
			fmt.Printf("archived %s (%s); its branch %s and worktree stay\n", s.Name, s.ID, s.Branch)
		} else {
			fmt.Printf("restored %s (%s)\n", s.Name, s.ID)
		}
		return nil
	case "rm", "delete":
		fs := flag.NewFlagSet("rm", flag.ContinueOnError)
		rmWT := fs.Bool("rm-worktree", false, "also remove its worktree if it has no uncommitted changes")
		ref, err := parseInterspersed(fs, rest)
		if err != nil {
			return err
		}
		if len(ref) != 1 {
			return usageError{"usage: orbyte rm <name|id> [--rm-worktree]"}
		}
		res, err := c.Delete(ctx, ref[0], *rmWT)
		if err != nil {
			return err
		}
		fmt.Printf("deleted %s; its git branch stays\n", res.Name)
		if res.WorktreeRemoved {
			fmt.Println("worktree removed")
		} else if res.WorktreeNote != "" {
			fmt.Println(res.WorktreeNote)
		}
		return nil
	case "kill":
		fs := flag.NewFlagSet("kill", flag.ContinueOnError)
		rm := fs.Bool("rm-worktree", false, "remove the worktree if it has no uncommitted changes")
		ref, err := parseInterspersed(fs, rest)
		if err != nil {
			return err
		}
		if len(ref) != 1 {
			return usageError{"usage: orbyte kill <name|id> [--rm-worktree]"}
		}
		res, err := c.Kill(ctx, ref[0], *rm)
		if err != nil {
			return err
		}
		fmt.Printf("stopped %s (%s)\n", res.Session.Name, res.Session.RoleLabel)
		if res.WorktreeRemoved {
			fmt.Println("worktree removed")
		} else if res.Note != "" {
			fmt.Println(res.Note)
		}
		return nil
	}
	return usageError{fmt.Sprintf("unknown command %q\n\n%s", cmd, usage)}
}

// parseInterspersed lets flags appear before or after positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, usageError{err.Error()}
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func runSpawn(ctx context.Context, c client.Client, args []string) error {
	fs := flag.NewFlagSet("spawn", flag.ContinueOnError)
	repo := fs.String("repo", ".", "repository path")
	role := fs.String("role", "dev", "dev | qa | review | core")
	name := fs.String("name", "", "crew name")
	mission := fs.String("mission", "", "ticket key label")
	issue := fs.String("issue", "", "Jira issue key")
	model := fs.String("model", "", "Claude model for this agent (opus, sonnet, haiku, fable or an id)")
	force := fs.Bool("force", false, "start even if the ticket links to another repository")
	agentCLI := fs.String("agent", "", "coding agent: claude, codex, antigravity, gemini, opencode, copilot or grok (default: the role's setting)")
	target := fs.String("target", "", "branch the work merges into, e.g. release (default: the repository's base branch)")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	prompt := strings.TrimSpace(strings.Join(pos, " "))
	if prompt == "" && *issue == "" {
		return usageError{`usage: orbyte spawn [--repo path] [--role dev|qa|review] [--name N] [--issue KEY] "<task>"`}
	}
	abs, err := filepath.Abs(*repo)
	if err != nil {
		return err
	}
	s, err := c.Spawn(ctx, client.SpawnRequest{Repo: abs, Prompt: prompt, Role: *role, Name: *name, Mission: *mission, Issue: *issue, Model: *model, Force: *force, Agent: *agentCLI, Target: *target})
	if err != nil {
		return err
	}
	if s.Mission != "" {
		fmt.Printf("%s joined the crew as %s on %s (%s)\n", s.Name, s.RoleLabel, s.Mission, s.Branch)
	} else {
		fmt.Printf("%s joined the crew as %s on %s\n", s.Name, s.RoleLabel, s.Branch)
	}
	fmt.Printf("  worktree: %s\n", s.Worktree)
	if os.Getenv("ORBYTE_SESSION_ID") == "" { // run by you, not by Core
		fmt.Printf("  watch:    orbyte attach %s\n", s.Name)
	}
	return nil
}

func runList(ctx context.Context, c client.Client, args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	all := fs.Bool("all", false, "include stopped agents (not archived ones)")
	archived := fs.Bool("archived", false, "show archived agents only")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	list, err := c.List(ctx)
	if err != nil {
		return err
	}
	var shown []daemon.SessionDTO
	for _, s := range list {
		switch {
		case *archived:
			if s.Archived {
				shown = append(shown, s)
			}
		case !s.Archived && (*all || !s.Terminated):
			shown = append(shown, s)
		}
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(shown)
	}
	if len(shown) == 0 {
		fmt.Println(`No crew members yet. Start one with: orbyte spawn "your task"`)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tROLE\tSTATUS\tMISSION\tPR\tTOKENS\tBRANCH\tSINCE\tID")
	for _, s := range shown {
		mission := s.Mission
		if mission == "" {
			mission = "-"
		}
		pr := "-"
		if s.PR != nil {
			mark := "#"
			if s.PR.Provider == "gitlab" {
				mark = "!"
			}
			pr = fmt.Sprintf("%s%d", mark, s.PR.Number)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Name, s.RoleLabel, s.Status, mission, pr, tokens(s.Usage), s.Branch, ago(s.ActivityAt), s.ID)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, s := range shown {
		if s.Attention != "" && s.Status == domain.StatusNeedsInput {
			fmt.Printf("%s needs you: %s\n", s.Name, s.Attention)
		}
		if s.Watch.Problem != "" {
			fmt.Printf("%s: can't watch its PR: %s\n", s.Name, s.Watch.Problem)
		}
		if s.Watch.Held != "" {
			fmt.Printf("%s: %s\n", s.Name, s.Watch.Held)
		}
	}
	return nil
}

func runCore(ctx context.Context, c client.Client, args []string) error {
	if len(args) == 0 {
		return usageError{`usage: orbyte core start [--fresh] | orbyte core "<message>" | orbyte core attach | orbyte core stop`}
	}
	switch args[0] {
	case "start":
		fresh := len(args) > 1 && args[1] == "--fresh"
		s, err := c.StartCore(ctx, fresh)
		if err != nil {
			return err
		}
		fmt.Printf("%s is running. Talk to it with: orbyte core \"...\"  (or in the app: click Core)\n", s.Name)
		return nil
	case "attach":
		s, err := c.Core(ctx)
		if err != nil {
			return err
		}
		a := exec.Command(s.Attach[0], s.Attach[1:]...)
		a.Stdin, a.Stdout, a.Stderr = os.Stdin, os.Stdout, os.Stderr
		return a.Run()
	case "stop":
		s, err := c.Core(ctx)
		if err != nil {
			return err
		}
		if _, err := c.Kill(ctx, string(s.ID), false); err != nil {
			return err
		}
		fmt.Println("Core stopped. Workers keep running.")
		return nil
	}
	s, err := c.Core(ctx)
	if err != nil {
		if s, err = c.StartCore(ctx, false); err != nil {
			return err
		}
		fmt.Print("Starting Core")
		for i := 0; i < 60 && s.Activity == domain.ActivityStarting; i++ {
			time.Sleep(time.Second)
			fmt.Print(".")
			if s, err = c.Core(ctx); err != nil {
				return err
			}
		}
		fmt.Println()
	}
	if _, err := c.Send(ctx, string(s.ID), strings.Join(args, " ")); err != nil {
		return err
	}
	fmt.Printf("Sent to %s. Its answer appears in the app, or with: orbyte peek %s\n", s.Name, s.Name)
	return nil
}

func runHistory(ctx context.Context, c client.Client, args []string) error {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	last := fs.Int("last", 40, "how many entries from the end (0: all Orbyte keeps)")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"usage: orbyte history <name|id> [--last N]"}
	}
	res, err := c.Chat(ctx, pos[0], -1, -1)
	if err != nil {
		return err
	}
	if len(res.Items) == 0 {
		fmt.Println(res.Note)
		return nil
	}
	items := res.Items
	if *last > 0 && len(items) > *last {
		items = items[len(items)-*last:]
		fmt.Printf("(last %d entries; --last 0 for all)\n\n", *last)
	} else if res.Start > res.Base {
		fmt.Print("(older entries are not kept here)\n\n")
	}
	name := pos[0]
	if s, err := c.Get(ctx, pos[0]); err == nil {
		name = s.Name
	}
	clip := func(t string) string {
		if len(t) > 1500 {
			return t[:1500] + " …"
		}
		return t
	}
	for _, it := range items {
		switch it.Kind {
		case "user":
			label := it.From
			if it.Task {
				label = "Task from " + it.From
			}
			fmt.Printf("[%s] %s\n\n", label, clip(it.Text))
		case "assistant":
			fmt.Printf("%s: %s\n\n", name, clip(it.Text))
		case "tool":
			mark := ""
			if it.Error {
				mark = "  (failed)"
			}
			fmt.Printf("  · %s %s%s\n", it.Tool, it.Input, mark)
		default:
			fmt.Printf("  -- %s\n", it.Text)
		}
	}
	return nil
}

func runRepos(ctx context.Context, c client.Client, args []string) error {
	if len(args) > 0 && args[0] == "clone" {
		if len(args) != 2 {
			return usageError{"usage: orbyte repos clone <https://host/owner/repo | git@host:owner/repo | host/owner/repo>"}
		}
		fmt.Printf("Cloning %s…\n", args[1])
		l, cloned, err := c.CloneRepo(ctx, args[1])
		if err != nil {
			return err
		}
		if cloned {
			fmt.Printf("Cloned into %s\n", l.Path)
		} else {
			fmt.Printf("Already on this computer: %s\n", l.Path)
		}
		fmt.Printf("Use it with --repo %s\n", l.Path)
		return nil
	}
	fs := flag.NewFlagSet("repos", flag.ContinueOnError)
	issue := fs.String("issue", "", "Jira issue key: show which repository it links to")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	res, err := c.Repos(ctx, *issue)
	if err != nil {
		return err
	}
	if *issue != "" {
		if len(res.Wanted) == 0 {
			fmt.Printf("%s does not link to a repository.\n", *issue)
		} else {
			fmt.Printf("%s links to %s\n", *issue, strings.Join(res.Wanted, ", "))
		}
	}
	if len(res.Repos) == 0 {
		fmt.Println("No repositories yet. Plan or spawn with --repo <path> to add one.")
	} else {
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tREMOTE\tPATH")
		for _, r := range res.Repos {
			mark := ""
			if r.Match {
				mark = "  ← " + *issue
			}
			fmt.Fprintf(tw, "%s\t%s\t%s%s\n", r.Name, orDash(r.Remote), r.Path, mark)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if *issue != "" && len(res.Wanted) > 0 {
		found := false
		for _, r := range res.Repos {
			found = found || r.Match
		}
		if !found {
			fmt.Printf("No checkout of %s here yet: clone it, then plan with --repo <that folder>.\n", res.Wanted[0])
		}
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func runPlan(ctx context.Context, c client.Client, args []string) error {
	usage := usageError{`usage: orbyte plan start [--repo path] [--issue KEY] [--skip qa,review] [--force] ["task"] | ls | show KEY | approve KEY | revise KEY "feedback" | skip KEY qa|review | cancel KEY`}
	if len(args) == 0 {
		return usage
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "start":
		fs := flag.NewFlagSet("plan start", flag.ContinueOnError)
		repo := fs.String("repo", "", "repository path (default: the current folder)")
		issue := fs.String("issue", "", "Jira issue key")
		skip := fs.String("skip", "", "roles to leave out: qa, review or qa,review")
		force := fs.Bool("force", false, "plan here even if the ticket links to another repository")
		pos, err := parseInterspersed(fs, rest)
		if err != nil {
			return err
		}
		if *repo == "" {
			if os.Getenv("ORBYTE_AGENT_NAME") != "" {
				// An agent's current folder is its own worktree of some other
				// repository: it must say which repository the user means.
				return usageError{"pass --repo <path> with the repository the user means (orbyte repos lists the known ones)"}
			}
			*repo = "."
		}
		abs, err := filepath.Abs(*repo)
		if err != nil {
			return err
		}
		var skips []string
		if *skip != "" {
			skips = []string{*skip}
		}
		p, err := c.StartPlan(ctx, abs, *issue, strings.Join(pos, " "), skips, *force)
		if err != nil {
			return err
		}
		fmt.Printf("Core is planning %s. When the plan is ready: orbyte plan show %s\n", p.Key, p.Key)
		return nil
	case "ls":
		plans, err := c.Plans(ctx)
		if err != nil {
			return err
		}
		if len(plans) == 0 {
			fmt.Println(`No plans yet. Start one with: orbyte plan start --issue PAY-142`)
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "KEY\tSTATUS\tTASKS\tSUMMARY")
		for _, p := range plans {
			done := 0
			for _, t := range p.Tasks {
				if t.Status == domain.TaskDone {
					done++
				}
			}
			sum := p.Summary
			if len(sum) > 70 {
				sum = sum[:67] + "..."
			}
			fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%s\n", p.Key, p.Status, done, len(p.Tasks), sum)
		}
		return tw.Flush()
	case "show":
		if len(rest) != 1 {
			return usage
		}
		p, err := c.Plan(ctx, rest[0])
		if err != nil {
			return err
		}
		printPlan(p)
		return nil
	case "approve", "cancel":
		if len(rest) != 1 {
			return usage
		}
		p, err := c.PlanAction(ctx, rest[0], sub, "")
		if err != nil {
			return err
		}
		printPlan(p)
		return nil
	case "skip":
		if len(rest) != 2 {
			return usage
		}
		p, err := c.PlanAction(ctx, rest[0], "skip", rest[1])
		if err != nil {
			return err
		}
		printPlan(p)
		return nil
	case "revise":
		if len(rest) < 2 {
			return usage
		}
		p, err := c.PlanAction(ctx, rest[0], "revise", strings.Join(rest[1:], " "))
		if err != nil {
			return err
		}
		fmt.Printf("Sent to Core. Plan %s is being revised (revision %d).\n", p.Key, p.Revisions)
		return nil
	case "submit": // used by Core inside its terminal
		if len(rest) != 1 {
			return usageError{"usage: orbyte plan submit <plan.json>"}
		}
		id := os.Getenv("ORBYTE_SESSION_ID")
		if id == "" {
			return errors.New("orbyte plan submit is run by Core inside its own terminal")
		}
		raw, err := os.ReadFile(rest[0])
		if err != nil {
			return err
		}
		p, err := c.SubmitPlan(ctx, id, string(raw))
		if err != nil {
			return err
		}
		fmt.Printf("Plan %s accepted with %d tasks and sent to the user for approval. Wait for their answer.\n", p.Key, len(p.Tasks))
		return nil
	}
	return usage
}

func printPlan(p domain.Plan) {
	fmt.Printf("%s · %s", p.Key, p.Status)
	for _, r := range p.Skip {
		fmt.Printf(" · no %s", r.Label())
	}
	fmt.Println()
	if p.Summary != "" {
		fmt.Printf("%s\n", p.Summary)
	}
	if p.Feedback != "" && p.Status == domain.PlanDrafting {
		fmt.Printf("Revising after feedback: %s\n", p.Feedback)
	}
	for _, t := range p.Tasks {
		deps := ""
		if len(t.DependsOn) > 0 {
			deps = " after " + strings.Join(t.DependsOn, ", ")
		}
		fmt.Printf("\n  %s  %-6s %-8s %s%s\n", t.ID, t.Role.Label(), t.Status, t.Title, deps)
		if t.Note != "" {
			fmt.Printf("      %s\n", t.Note)
		}
	}
	if p.Status == domain.PlanProposed {
		fmt.Printf("\nApprove: orbyte plan approve %s   Change it: orbyte plan revise %s \"...\"\n", p.Key, p.Key)
	}
}

func runPR(ctx context.Context, c client.Client, args []string) error {
	if len(args) > 0 && args[0] == "comment" {
		return runPRComment(ctx, c, args[1:])
	}
	if len(args) > 0 && args[0] == "comments" {
		ref := os.Getenv("ORBYTE_SESSION_ID")
		if len(args) == 2 {
			ref = args[1]
		}
		if ref == "" || len(args) > 2 {
			return usageError{"usage: orbyte pr comments [name]"}
		}
		s, cs, err := c.PRComments(ctx, ref)
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			fmt.Printf("No open comments on %s.\n", s.PR.URL)
			return nil
		}
		for _, x := range cs {
			state := "not sent yet"
			if !x.SentAt.IsZero() {
				state = "sent"
			}
			where := ""
			if w := x.Where(); w != "" {
				where = " on " + w
			}
			text := strings.Join(strings.Fields(x.Text()), " ")
			if len(text) > 100 {
				text = text[:100] + "…"
			}
			fmt.Printf("%s  %s%s  [%s]\n    %s\n", x.ID, x.From(), where, state, text)
		}
		return nil
	}
	if len(args) == 0 || args[0] != "open" {
		return usageError{"usage: orbyte pr open [name|id] [--draft] [--base B] [--title T] | orbyte pr comments [name] | orbyte pr comment <dev> ..."}
	}
	fs := flag.NewFlagSet("pr open", flag.ContinueOnError)
	draft := fs.Bool("draft", false, "open as draft")
	base := fs.String("base", "", "target branch (default: the repo's default branch)")
	title := fs.String("title", "", "title (default: first commit subject, prefixed with the ticket)")
	pos, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	ref := os.Getenv("ORBYTE_SESSION_ID") // set inside every agent's terminal
	if len(pos) == 1 {
		ref = pos[0]
	} else if len(pos) > 1 || ref == "" {
		return usageError{"usage: orbyte pr open [name|id] [--draft] [--base B] [--title T]"}
	}
	s, err := c.OpenPR(ctx, ref, *base, *title, *draft)
	if err != nil {
		return err
	}
	kind := "PR"
	if s.PR.Provider == "gitlab" {
		kind = "MR"
	}
	fmt.Printf("%s %s #%d: %s\n%s\nOrbyte will watch CI and send failures back to %s.\n", s.Name, kind, s.PR.Number, s.PR.Title, s.PR.URL, s.Name)
	return nil
}

// runPRComment leaves a review comment on a Dev agent's PR/MR.
func runPRComment(ctx context.Context, c client.Client, args []string) error {
	fs := flag.NewFlagSet("pr comment", flag.ContinueOnError)
	file := fs.String("file", "", "file the comment is about")
	line := fs.Int("line", 0, "line in the new version of --file")
	summary := fs.Bool("summary", false, "the reviewer's closing verdict")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 || (*line > 0 && *file == "") {
		return usageError{`usage: orbyte pr comment <dev> [--file path --line N | --summary] "text"`}
	}
	res, err := c.CommentPR(ctx, pos[0], *file, *line, pos[1], *summary)
	if err != nil {
		return err
	}
	if res.Note != "" {
		fmt.Println(res.Note)
	} else if res.Session.PR != nil {
		fmt.Printf("Commented on %s.\n", res.Session.PR.URL)
	}
	return nil
}

func runJira(ctx context.Context, c client.Client, args []string) error {
	if len(args) == 0 || args[0] != "ls" {
		return usageError{`usage: orbyte jira ls [--jql "<query>"]`}
	}
	fs := flag.NewFlagSet("jira ls", flag.ContinueOnError)
	jql := fs.String("jql", "", "JQL query (default: ORBYTE_JIRA_JQL)")
	if _, err := parseInterspersed(fs, args[1:]); err != nil {
		return err
	}
	used, issues, err := c.JiraIssues(ctx, *jql)
	if err != nil {
		return err
	}
	if len(issues) == 0 {
		fmt.Printf("No tickets match: %s\n", used)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tTYPE\tPRIORITY\tSTATUS\tSUMMARY")
	for _, i := range issues {
		sum := i.Summary
		if len(sum) > 70 {
			sum = sum[:67] + "..."
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", i.Key, i.Type, i.Priority, i.Status, sum)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Printf("\nStart one with: orbyte spawn --issue %s\n", issues[0].Key)
	return nil
}

// tokens shows total tokens processed (input incl. cache, plus output).
func tokens(u domain.Usage) string {
	n := u.Input + u.CacheWrite + u.CacheRead + u.Output
	switch {
	case n == 0:
		return "-"
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
}

// runHook is called by Claude Code hooks. It must stay silent on stdout and
// always exit 0 so a stopped daemon never breaks the agent.
func runHook(cfg config.Config, args []string) error {
	id := os.Getenv("ORBYTE_SESSION_ID")
	if len(args) != 2 || id == "" {
		return nil
	}
	addr := os.Getenv("ORBYTE_ADDR")
	if addr == "" {
		addr = cfg.Addr
	}
	// Claude Code passes the hook a JSON payload on stdin; keep the transcript path.
	transcript := ""
	var detail claudecode.HookDetail
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
		raw, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		var payload struct {
			TranscriptPath   string         `json:"transcript_path"`
			NotificationType string         `json:"notification_type"`
			Message          string         `json:"message"`
			ToolName         string         `json:"tool_name"`
			ToolInput        map[string]any `json:"tool_input"`
			Error            string         `json:"error"`
			Reason           string         `json:"reason"`
			LastMessage      string         `json:"last_assistant_message"`
		}
		if json.Unmarshal(raw, &payload) == nil {
			transcript = payload.TranscriptPath
			detail = claudecode.HookDetail{NotificationType: payload.NotificationType, Message: payload.Message,
				ToolName: payload.ToolName, ToolSummary: claudecode.SummarizeToolInput(payload.ToolInput)}
			if args[1] == "stop-failure" {
				detail.Error, detail.Message = payload.Error, domain.Clip(payload.LastMessage, 600)
			}
			if args[1] == "session-end" {
				detail.Reason = payload.Reason
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = client.New(addr, 2*time.Second).HookFull(ctx, id, args[0], args[1], transcript, detail)
	return nil
}

func runStart(cfg config.Config) error {
	dropStaleLauncher()
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	logFile, err := os.OpenFile(cfg.LogPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	log := slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, logFile), nil))

	if _, err := exec.LookPath("tmux"); err != nil && !ownTerminals() {
		return errors.New("tmux is not installed (macOS: brew install tmux; Linux: apt install tmux)")
	}
	if _, err := exec.LookPath("git"); err != nil && runtime.GOOS == "windows" {
		return errors.New("Git is not installed: get Git for Windows from https://git-scm.com/downloads/win, then open Orbyte again")
	}
	agent := claudecode.New()
	if exe, err := os.Executable(); err == nil && agent.RolePrompt {
		// Each agent's status line saves the plan's usage limits (and runs
		// your own status line too).
		agent.StatusLine = sys.ShellPath(exe) + " statusline"
	}
	if _, err := exec.LookPath(agent.Command[0]); err != nil {
		log.Warn("agent command not found on PATH; spawns will fail until it is installed", "command", agent.Command[0])
	}
	st, err := store.OpenFile(cfg.StatePath())
	if err != nil {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(bin); err == nil {
		bin = resolved
	}
	if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(bin), `\windowsapps\`) {
		// The Microsoft Store's copy: its folder changes with each version,
		// this alias stays, and agents keep the path in their hooks.
		if alias := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", "orbyte.exe"); fileExists(alias) {
			bin = alias
		}
	}
	// Agents call orbyte by name; make that this binary even when it is not
	// on the user's PATH (inside Orbyte.app, for example).
	os.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	prefs, err := settings.Open(cfg.SettingsPath())
	if err != nil {
		return err
	}
	applySettings(&cfg, prefs)
	sec := &secrets.Store{File: filepath.Join(cfg.DataDir, "secrets.json")}
	applySecrets(&cfg, sec)
	lc := lifecycle.Manager{Store: st}
	if n := lc.ClearStaleWaiting(context.Background()); n > 0 {
		log.Info("cleared stale needs-you flags", "sessions", n)
	}
	router := scm.Router{}
	if gh, err := github.New(github.Config{APIURL: cfg.SCM.GitHubAPIURL, Token: cfg.SCM.GitHubToken}, nil); err == nil {
		router.Providers = append(router.Providers, gh)
		log.Info("github enabled", "api", firstNonEmpty(cfg.SCM.GitHubAPIURL, "https://api.github.com"), "token", firstNonEmpty(cfg.SCM.GitHubTokenFrom, "environment"))
	} else {
		log.Info("github disabled", "reason", err.Error())
	}
	if gl, err := gitlab.New(gitlab.Config{BaseURL: cfg.SCM.GitLabURL, Token: cfg.SCM.GitLabToken}, nil); err == nil {
		router.Providers = append(router.Providers, gl)
		log.Info("gitlab enabled", "url", firstNonEmpty(cfg.SCM.GitLabURL, "https://gitlab.com"))
	} else {
		log.Info("gitlab disabled", "reason", err.Error())
	}
	rt := terminals(cfg, bin)
	srv := &daemon.Server{
		Log: log,
		Sessions: session.Manager{
			Store: st, Lifecycle: lc, Worktrees: workspace.Manager{Root: cfg.WorktreeRoot()},
			Runtime: rt, Agent: agent, Codex: codex.New(bin), OrbyteBin: bin, Addr: cfg.Addr, MaxLive: cfg.MaxAgents, SCM: router, Settings: prefs,
			// Each worktree Orbyte makes is trusted in Claude Code, so agents
			// don't wait at its "Do you trust this folder?" prompt.
			TrustFolder: func(dir string) error {
				err := claudecode.TrustFolder(claudecode.ConfigPath(), dir)
				if err != nil {
					log.Warn("could not mark the folder as trusted in Claude Code", "dir", dir, "err", err)
				}
				return err
			},
			TrustCodexFolder: func(dir string) error {
				err := codex.TrustFolder(codex.Home(), dir)
				if err != nil {
					log.Warn("could not mark the folder as trusted in Codex", "dir", dir, "err", err)
				}
				return err
			},
		},
		StartedWith: daemon.SettingsSnapshot(prefs),
	}
	srv.Observer = &observe.Observer{Store: st, Lifecycle: lc, Router: router, Sender: rt, Log: log, OnNewPR: srv.OnNewPR,
		NoResolve: os.Getenv("ORBYTE_RESOLVE_THREADS") == "0"}
	if prefs.CoreAutostart() {
		go func() {
			time.Sleep(time.Second)
			if s, err := srv.Sessions.StartCore(context.Background()); err != nil {
				log.Warn("core autostart", "err", err)
			} else {
				log.Info("core running", "name", s.Name)
			}
		}()
	}
	srv.UI = ui.Handler()
	srv.ClaudeDir = os.Getenv("CLAUDE_CONFIG_DIR")
	if srv.ClaudeDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			srv.ClaudeDir = filepath.Join(home, ".claude")
		}
	}
	srv.CodexDir = codex.Home()
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log,
		PlanDir: filepath.Join(cfg.DataDir, "plans"), OnDevStart: srv.AnnounceStart}
	for _, p := range router.Providers {
		srv.CodeHosts = append(srv.CodeHosts, p.Name())
	}
	log.Info("desktop UI", "url", "http://"+cfg.Addr+"/", "open", "orbyte ui")
	srv.DefaultJQL, srv.StartStatus = cfg.Jira.JQL, cfg.Jira.StartStatus
	if jc, err := jira.New(jira.Config{BaseURL: cfg.Jira.URL, Email: cfg.Jira.Email, Token: cfg.Jira.Token}, nil); err != nil {
		srv.TrackerErr = err
		log.Info("jira disabled", "reason", err.Error())
	} else {
		srv.Tracker = jc
		log.Info("jira enabled", "site", cfg.Jira.URL, "jql", cfg.Jira.JQL, "startStatus", cfg.Jira.StartStatus)
	}
	srv.Notifier = &notify.Notifier{Desktop: prefs.NotifyDesktop, NtfyURL: strings.TrimSpace(os.Getenv("ORBYTE_NTFY_URL")),
		NtfyToken: os.Getenv("ORBYTE_NTFY_TOKEN"), HTTP: &http.Client{Timeout: 10 * time.Second}, Log: log}
	if srv.Notifier.NtfyURL != "" && !strings.HasPrefix(srv.Notifier.NtfyURL, "https://") && !strings.HasPrefix(srv.Notifier.NtfyURL, "http://") {
		log.Warn("ORBYTE_NTFY_URL must be a URL such as https://ntfy.sh/your-secret-topic; phone pushes are off")
		srv.Notifier.NtfyURL = ""
	}
	srv.IntakePath = filepath.Join(cfg.DataDir, "intake.json")
	srv.JiraSyncPath = filepath.Join(cfg.DataDir, "jira-sync.json")
	srv.UpdateDir = filepath.Join(cfg.DataDir, "update")
	srv.DataDir = cfg.DataDir
	srv.PhoneDir = cfg.DataDir
	phoneAddr := prefs.Value("remote.addr", "")
	srv.Connections = connections(cfg, srv, agent)
	srv.JiraToken = cfg.Jira.Token
	srv.Secrets = sec
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv.Shutdown = stop
	restart := false
	// The new environment is read from your login shell while the old
	// daemon is still shutting down, not after: a slow ~/.bashrc then costs
	// the restart nothing extra.
	type envResult struct {
		env []string
		err error
	}
	freshEnv := make(chan envResult, 1)
	srv.Restart = func() {
		restart = true
		go func() { e, err := shellEnv(os.Environ()); freshEnv <- envResult{e, err} }()
		stop()
	}
	srv.ApplyPhoneSettings() // works out the phone URL
	srv.StartPhone(ctx, phoneAddr, ui.PhoneHandler())
	log.Info("state", "dir", cfg.DataDir, "crew", crewSummary(ctx, st))
	if err := srv.Run(ctx, cfg.Addr); err != nil || !restart {
		return err
	}
	// Restart in place: same binary and arguments, with settings read
	// afresh and the environment read again from your login shell, so a
	// token you just added to ~/.bashrc or ~/.zshrc is picked up.
	log.Info("restarting")
	env := os.Environ()
	if r := <-freshEnv; r.err == nil {
		env = r.env
	} else {
		log.Warn("kept the old environment: could not read your shell's", "err", r.err)
	}
	logFile.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return sys.Restart(exe, os.Args, env)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func crewSummary(ctx context.Context, st store.Store) string {
	all, err := st.List(ctx)
	if err != nil {
		return "unknown"
	}
	live := 0
	for _, s := range all {
		if !s.Terminated && s.Activity != domain.ActivityExited {
			live++
		}
	}
	return fmt.Sprintf("%d live, %d total", live, len(all))
}

// runSetup checks the tools Orbyte needs and opens Claude Code once in the
// worktree root, so you sign in and Claude creates its config. Trust for
// each new worktree is then recorded by the daemon (claudecode.TrustFolder):
// Claude Code does not reliably carry a parent folder's trust to subfolders.
func runSetup(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	force := fs.Bool("force", false, "run the trust step again")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	fmt.Println("Orbyte setup")
	ok := true
	gitHint := "install Xcode command line tools: xcode-select --install"
	if runtime.GOOS == "windows" {
		gitHint = "install Git for Windows: https://git-scm.com/downloads/win"
	}
	for _, t := range []struct{ bin, hint string }{
		{"git", gitHint},
		{"tmux", "brew install tmux"},
		{"claude", "install Claude Code: https://docs.claude.com/en/docs/claude-code"},
	} {
		if t.bin == "tmux" && ownTerminals() {
			continue
		}
		if p, err := exec.LookPath(t.bin); err == nil {
			fmt.Printf("  ok      %-7s %s\n", t.bin, p)
		} else {
			fmt.Printf("  missing %-7s %s\n", t.bin, t.hint)
			ok = false
		}
	}
	if !ok {
		return errors.New("install the missing tools, then run `orbyte setup` again")
	}
	root := cfg.WorktreeRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(cfg.SetupMarkerPath()); err == nil && !*force {
		fmt.Printf("  ok      trust   %s (already done; --force to redo)\n", root)
		return nil
	}
	fmt.Printf("\nClaude Code will now open in %s.\n", root)
	fmt.Println("Sign in if it asks, choose Yes when it asks whether you trust this folder, then type /exit.")
	fmt.Println("After this, Orbyte marks each worktree it creates as trusted, so agents don't stop to ask.")
	fmt.Print("\nPress Enter to continue...")
	_, _ = fmt.Scanln()
	c := exec.Command("claude")
	c.Dir = root
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("claude exited with an error (%v); run `orbyte setup` again", err)
	}
	marker := fmt.Sprintf("{\"trustedRoot\": %q, \"at\": %q}\n", root, time.Now().Format(time.RFC3339))
	if err := os.WriteFile(cfg.SetupMarkerPath(), []byte(marker), 0o600); err != nil {
		return err
	}
	fmt.Println("\nSetup done. Start the daemon with: orbyte start")
	return nil
}

// applySettings fills in what the Settings page saved for anything the
// shell did not set. The shell always wins.
func applySettings(cfg *config.Config, prefs *settings.Store) {
	if v := os.Getenv("ORBYTE_JIRA_URL"); v == "" {
		cfg.Jira.URL = prefs.Value("jira.url", "")
	}
	if v := os.Getenv("ORBYTE_JIRA_EMAIL"); v == "" {
		cfg.Jira.Email = prefs.Value("jira.email", "")
	}
	if v := os.Getenv("ORBYTE_JIRA_JQL"); v == "" {
		cfg.Jira.JQL = prefs.Value("jira.jql", config.DefaultJQL)
	}
	if v := os.Getenv("ORBYTE_JIRA_START_STATUS"); v == "" {
		cfg.Jira.StartStatus = prefs.Value("jira.startStatus", "")
	}
	if v := os.Getenv("ORBYTE_GITLAB_URL"); v == "" {
		cfg.SCM.GitLabURL = prefs.Value("gitlabUrl", "")
	}
	if v := os.Getenv("ORBYTE_GITHUB_API_URL"); v == "" {
		if api := prefs.Value("githubApiUrl", ""); api != cfg.SCM.GitHubAPIURL {
			cfg.SCM.GitHubAPIURL = api
			if cfg.SCM.GitHubTokenFrom == "gh auth token" || cfg.SCM.GitHubToken == "" {
				// The gh login is per host: ask again for the configured one.
				cfg.SCM.GitHubToken = config.GHToken(api)
				cfg.SCM.GitHubTokenFrom = map[bool]string{true: "gh auth token"}[cfg.SCM.GitHubToken != ""]
			}
		}
	}
	cfg.MaxAgents = prefs.MaxAgents()
}

// applySecrets uses the tokens saved in Settings (kept in the system
// keychain). A token saved there wins over one exported in your shell: you
// set it in Orbyte more recently, on purpose.
func applySecrets(cfg *config.Config, sec *secrets.Store) {
	ctx := context.Background()
	if v, _ := sec.Get(ctx, secrets.GitHub); v != "" {
		cfg.SCM.GitHubToken, cfg.SCM.GitHubTokenFrom = v, "orbyte"
	}
	if v, _ := sec.Get(ctx, secrets.GitLab); v != "" {
		cfg.SCM.GitLabToken, cfg.SCM.GitLabTokenFrom = v, "orbyte"
	}
	if v, _ := sec.Get(ctx, secrets.Jira); v != "" {
		cfg.Jira.Token, cfg.Jira.TokenFrom = v, "orbyte"
	}
}

// connections reports, for the Settings page, which services the daemon
// could reach at startup. No token leaves the daemon.
func connections(cfg config.Config, srv *daemon.Server, agent claudecode.Adapter) daemon.Connections {
	var c daemon.Connections
	c.GitHub.Connected = cfg.SCM.GitHubToken != ""
	c.GitHub.From = firstNonEmpty(cfg.SCM.GitHubTokenFrom, map[bool]string{true: "environment"}[c.GitHub.Connected])
	c.GitHub.API = firstNonEmpty(cfg.SCM.GitHubAPIURL, "https://api.github.com")
	c.GitLab.Connected = cfg.SCM.GitLabToken != ""
	c.GitLab.From = firstNonEmpty(cfg.SCM.GitLabTokenFrom, map[bool]string{true: "environment"}[c.GitLab.Connected])
	c.Jira.From = firstNonEmpty(cfg.Jira.TokenFrom, map[bool]string{true: "environment"}[cfg.Jira.Token != ""])
	if srv.Secrets != nil {
		c.Secrets = map[string]string{}
		for _, n := range []string{secrets.GitHub, secrets.GitLab, secrets.Jira} {
			if _, where := srv.Secrets.Get(context.Background(), n); where != "" {
				c.Secrets[n] = where
			}
		}
	}
	c.GitLab.URL = firstNonEmpty(cfg.SCM.GitLabURL, "https://gitlab.com")
	c.Jira.Connected = srv.Tracker != nil
	c.Jira.Site = cfg.Jira.URL
	c.Jira.TokenSet = cfg.Jira.Token != ""
	if srv.TrackerErr != nil && !errors.Is(srv.TrackerErr, jira.ErrNotConfigured) {
		c.Jira.Error = srv.TrackerErr.Error()
	}
	c.Claude.Command = agent.Command[0]
	_, err := exec.LookPath(agent.Command[0])
	c.Claude.Found = err == nil
	cx := codex.New("")
	c.Codex.Command = cx.Command[0]
	_, err = exec.LookPath(cx.Command[0])
	c.Codex.Found = err == nil
	for _, t := range term.Specs {
		c.Terminal = append(c.Terminal, daemon.TerminalCLI{ID: t.ID, Label: t.Label, Found: t.Found(), Install: t.Install, Needs: t.Needs})
	}
	return c
}

// runStatusLine is the status line command of Orbyte's Claude Code agents.
// Claude Code runs it on each update with a JSON of its state on stdin; the
// plan's usage limits in it are saved for Orbyte's meters. Then your own
// status line command (statusLine in ~/.claude/settings.json), if you have
// one, gets the same JSON and its output is shown as usual.
func runStatusLine(cfg config.Config, in io.Reader, out io.Writer) error {
	raw, _ := io.ReadAll(io.LimitReader(in, 1<<20))
	l := limits.FromStatusLine(raw, time.Now())
	if l != nil {
		_ = limits.Save(cfg.DataDir, l)
	}
	limits.MarkSeen(cfg.DataDir, l != nil, time.Now())
	cmd := userStatusLine()
	if cmd == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sh := exec.CommandContext(ctx, "sh", "-c", cmd) // on Windows: Git Bash's, when it is on PATH
	sh.Stdin = bytes.NewReader(raw)
	sh.Stdout = out
	sh.Stderr = io.Discard
	_ = sh.Run()
	return nil
}

// userStatusLine is the status line command in your own Claude Code
// settings, unless it is Orbyte's.
func userStatusLine() string {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".claude")
	}
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return ""
	}
	var s struct {
		StatusLine struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"statusLine"`
	}
	if json.Unmarshal(b, &s) != nil || s.StatusLine.Command == "" || strings.Contains(s.StatusLine.Command, "orbyte statusline") {
		return ""
	}
	return s.StatusLine.Command
}
