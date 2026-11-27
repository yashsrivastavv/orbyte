# ORBYTE

A central intelligence coordinating a crew of autonomous coding agents around a common objective.

ORBYTE runs Claude Code agents in parallel, each in its own git worktree and tmux session,
with a named role (Dev, QA, Review) so you always know whose hands a task is in.
See [PLAN.md](PLAN.md) for the roadmap.

## Status: Phase 0

Works today: a local daemon, a crew of named agents, a worktree and branch per agent, live status
from Claude Code hooks, rename, message, attach, stop, and Jira intake (list tickets, start an agent
from a ticket, optionally move the ticket and comment). Not yet: PRs, CI feedback, UI.

## Requirements

- macOS or Linux
- Go 1.22+ (to build), git, tmux (`brew install tmux`)
- Claude Code (`claude` on your PATH)

## Build and run

```sh
go build -o bin/orbyte ./cmd/orbyte
sudo ln -sf "$PWD/bin/orbyte" /usr/local/bin/orbyte   # or add bin/ to PATH

orbyte start            # terminal 1: the daemon (foreground)

cd ~/code/my-repo       # terminal 2
orbyte spawn --mission PAY-142 "Fix currency rounding on multi-leg refunds"
orbyte spawn --role qa "Write e2e tests for multi-leg refund rounding"
orbyte ls
orbyte attach Sentry    # watch or take over; detach with Ctrl-b d
orbyte send Forge "also handle the 5-leg case"
orbyte rename Sentry Hawk
orbyte kill Forge --rm-worktree   # keeps the worktree if it has uncommitted changes

# Jira
orbyte jira ls                    # tickets labelled "orbyte" that are not done
orbyte spawn --issue PAY-142 "keep the public API unchanged"
orbyte spawn --issue PAY-142 --role qa
```

```
NAME    ROLE  STATUS       MISSION  BRANCH           SINCE  ID
Forge   Dev   working      PAY-142  orbyte/m-430a06  12s    m-430a06
Sentry  QA    needs_input  -        orbyte/m-67ede5  3s     m-67ede5
```

## How it works

- `orbyte start` runs the daemon on `127.0.0.1:7733`; every other command is an HTTP client.
- `spawn` records the session, creates `~/.orbyte/worktrees/<repo>/<id>` on branch `orbyte/<id>`,
  writes Claude Code hooks into `.claude/settings.local.json` (excluded from git), and starts
  `claude --append-system-prompt "<role prompt>" "<task>"` in tmux socket `orbyte`.
- Hooks call `orbyte hooks claude-code <event>`; the daemon turns them into activity facts
  (`active`, `idle`, `waiting_input`, `blocked`). Status is derived from facts, never stored.
- A reaper probes tmux every 5 s. A failed probe is recorded, never treated as death.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `ORBYTE_DATA_DIR` | `~/.orbyte` | state, worktrees, `daemon.log` |
| `ORBYTE_ADDR` | `127.0.0.1:7733` | daemon address (loopback only) |
| `ORBYTE_CLAUDE_ARGS` | | extra Claude flags, e.g. `--permission-mode acceptEdits` |
| `ORBYTE_AGENT_CMD` | `claude` | replace the agent command (testing) |
| `ORBYTE_TMUX_SOCKET` | `orbyte` | tmux socket name |
| `ORBYTE_JIRA_URL` | | `https://your-site.atlassian.net` |
| `ORBYTE_JIRA_EMAIL` | | your Atlassian account email |
| `ORBYTE_JIRA_TOKEN` | | Atlassian API token (stays in the daemon, never logged) |
| `ORBYTE_JIRA_JQL` | `labels = orbyte AND statusCategory != Done ...` | which tickets `jira ls` shows |
| `ORBYTE_JIRA_START_STATUS` | off | e.g. `In Progress`: move the ticket and comment when a Dev agent starts |

## Develop

```sh
go vet ./... && go test -race ./...
```

Phase 0 uses only the Go standard library. First Phase 1 task: replace `internal/store`'s JSON
file with SQLite (`go get modernc.org/sqlite`) behind the same `store.Store` interface.

Design reference: [agent-orchestrator](https://github.com/AgentWrapper/agent-orchestrator) (Apache-2.0).
ORBYTE borrows its architecture; the code is written from scratch.
