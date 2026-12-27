# Architecture

How Orbyte is put together, for contributors. Back to the [README](../README.md).

```
 CLI / desktop app / phone ──HTTP──▶  daemon (127.0.0.1:7733, loopback only)
                                        ├─ session manager ─▶ git worktree + tmux + claude / codex
                                        ├─ lifecycle  ◀── Claude Code hooks, reaper probes (5 s)
                                        ├─ observer (30 s) ──▶ GitHub / GitLab: PRs, CI, job logs, reviews
                                        ├─ planner ──▶ Core plans tickets, tasks start in order
                                        ├─ Jira sync (15 s) ◀─▶ Jira: tickets in, one Orbyte card out
                                        └─ store (~/.orbyte)
```

## Rules the code keeps

- **One daemon, thin clients.** `orbyte start` runs the daemon; every other command, the desktop
  window and the phone app are HTTP clients of it. The daemon listens on loopback only and refuses
  requests from other websites (Origin and Host checks, JSON-only writes).
- **Facts are stored, status is derived.** The store keeps durable facts (an agent's activity, its
  PR, its events). What the board shows ("working", "ci_failed", "ready to merge") is computed from
  them when read, never stored.
- **One writer per fact.** Only `lifecycle` writes activity. Hooks and reaper probes report to it.
  A failed probe is recorded; it never marks an agent dead by itself.
- **Your code is never at risk.** Each agent has its own git worktree and branch. A worktree with
  uncommitted changes is never deleted, and nothing is ever typed into an agent that is waiting
  for you.
- **Tokens stay out of settings and logs.** They come from your shell, `gh` or `glab`, or from Settings, which keeps
  them in the system keychain (`internal/secrets`). Only without a keychain do they go in `~/.orbyte/secrets.json`,
  readable only by you.

## Packages

| Package | What it does |
| --- | --- |
| `cmd/orbyte` | The CLI, `orbyte start`, the app launchers and the hook entry point |
| `internal/daemon` | HTTP API (about 70 routes), live updates over SSE, the reaper, Jira sync, phone listener |
| `internal/session` | Starts, messages, restarts and stops agents; answers their menus; guards `origin`; remembers approved commands |
| `internal/lifecycle` | The only writer of activity facts, from hooks and probes |
| `internal/planner` | Core's plans: proposal, your approval, tasks started as their dependencies finish |
| `internal/observe` | Polls GitHub and GitLab for each agent's PR/MR, CI and review comments, and routes them back |
| `internal/agent/claudecode`, `codex` | Launch commands, role prompts, hooks and settings for each coding CLI |
| `internal/runtime/tmux` | Each agent's terminal: create, send text and keys, read the screen |
| `internal/workspace` | Git worktrees and branches, pushes, start points |
| `internal/scm/github`, `gitlab` | Pull and merge requests, CI, comments |
| `internal/tracker/jira` | Jira search, transitions, comments and Orbyte's ticket card |
| `internal/chatlog`, `usage` | Read Claude Code and Codex transcripts into the Chat view and token use |
| `internal/store`, `settings`, `config` | Durable facts, your settings, data folder and address |
| `internal/ui/static` | The desktop board (plain HTML, CSS and JavaScript, compiled into the binary) |
| `desktop/macos`, `desktop/linux` | The native windows around the board, and their menu bar or tray icon |
| `desktop/windows`, `internal/wsl` | The Windows app: a tray icon that runs the daemon, inside WSL or on Windows itself, and shows the board in its own window (WebView2) |
| `internal/runtime/ptyhost`, `vt` | Agents' terminals without tmux, on native Windows: one small host process per agent (ConPTY) that outlives the daemon, and the screen it keeps. `ORBYTE_RUNTIME=host` runs it on Linux, for testing |
| `internal/sys` | What each operating system does its own way: background programs, restarting, memory use |
| `ios/`, `android/` | The phone apps |

## An agent's life

1. `spawn` records the session and creates `~/.orbyte/worktrees/<repo>/<id>` on branch
   `orbyte/<id>`, starting from the repository's base branch as `origin` has it (or from an existing
   PR's branch when the task links one).
2. It writes Claude Code hooks and approved commands into `.claude/settings.local.json` (excluded
   from git) and marks the folder as trusted, so the agent does not stop at "Do you trust this folder?".
3. It starts `claude --append-system-prompt "<role prompt>" "<task>"` in its own tmux session on
   the socket `orbyte`.
4. Hooks call `orbyte hooks claude-code <event>`; the daemon turns each into an activity fact
   (working, needs input, idle) and, for permission requests, reads the menu from the screen.
5. The observer follows the agent's PR: CI failures, review comments and conflicts go back to it.
6. When it finishes, you sign off; QA and Review start on its branch if you choose them.

Design notes and the phase plan are in [PLAN.md](../PLAN.md).
