# ORBYTE

**Orbit + byte.** A central intelligence coordinating a crew of autonomous coding agents around a
common objective.

ORBYTE takes a Jira ticket and hands it to a crew of Claude Code agents, each working in its own git
worktree with a named role: Dev, QA or Review. You always know whose hands a task is in, and the
work moves from Dev to QA to a pull request while you approve from your laptop or phone.

> Status: early development (Phase 1 of 5). Runs locally on macOS and Linux.

## What works today

| Area | What you get |
| --- | --- |
| Crew | Named agents per role (Forge, Anvil for Dev; Sentry for QA; Lens for Review); rename any of them |
| Isolation | One git worktree and `orbyte/<id>` branch per agent; worktrees with uncommitted changes are never deleted |
| Runtime | Claude Code in its own tmux session, started with a role prompt (QA tests and reports, Dev implements) |
| Live status | Claude Code hooks report `working`, `needs_input`, `idle`; a reaper watches for exited agents |
| Jira | List tickets by JQL, start an agent from a ticket, optionally move the ticket and comment |
| Control | `send` a message, `attach` to watch or take over, `kill` to stop |

## Quick start

Requirements: macOS or Linux, Go 1.22+, git, tmux (`brew install tmux`), and
[Claude Code](https://docs.claude.com/en/docs/claude-code) (`claude` on your PATH).

```sh
git clone https://github.com/yashsrivastavv/orbyte.git
cd orbyte
go build -o bin/orbyte ./cmd/orbyte
sudo ln -sf "$PWD/bin/orbyte" /usr/local/bin/orbyte   # or add bin/ to your PATH

orbyte start                      # terminal 1: the daemon (foreground)
```

In a second terminal, inside any git repository:

```sh
orbyte spawn "Fix currency rounding on multi-leg refunds"
orbyte spawn --role qa "Write e2e tests for multi-leg refund rounding"
orbyte ls
```

```
NAME    ROLE  STATUS       MISSION  BRANCH           SINCE  ID
Forge   Dev   working      -        orbyte/m-430a06  12s    m-430a06
Sentry  QA    needs_input  -        orbyte/m-67ede5  3s     m-67ede5
```

```sh
orbyte attach Sentry              # watch or take over; detach with Ctrl-b d
orbyte send Forge "also handle the 5-leg case"
orbyte rename Sentry Hawk
orbyte kill Forge --rm-worktree   # keeps the worktree if it has uncommitted changes
```

## Jira

Create an [Atlassian API token](https://id.atlassian.com/manage-profile/security/api-tokens), then
start the daemon with:

```sh
export ORBYTE_JIRA_URL=https://your-site.atlassian.net
export ORBYTE_JIRA_EMAIL=you@example.com
export ORBYTE_JIRA_TOKEN=...            # stays in the daemon, never logged
orbyte start
```

Label tickets `orbyte` in Jira, then:

```sh
orbyte jira ls                                   # open tickets labelled "orbyte"
orbyte spawn --issue PAY-142 "keep the public API unchanged"
orbyte spawn --issue PAY-142 --role qa
```

The agent's task is built from the ticket's summary, link and description, plus your note.
Set `ORBYTE_JIRA_START_STATUS="In Progress"` to have ORBYTE move the ticket and add a comment when a
Dev agent starts. It is off by default.

## How it works

```
 CLI / desktop / phone ──HTTP──▶  daemon (127.0.0.1:7733)
                                    ├─ session manager ─▶ git worktree + tmux + claude
                                    ├─ lifecycle  ◀── Claude Code hooks, reaper probes
                                    ├─ Jira adapter
                                    └─ store (~/.orbyte)
```

- `orbyte start` runs the daemon on loopback; every other command is a thin HTTP client.
- `spawn` records the session, creates `~/.orbyte/worktrees/<repo>/<id>` on branch `orbyte/<id>`,
  writes Claude Code hooks into `.claude/settings.local.json` (excluded from git), and starts
  `claude --append-system-prompt "<role prompt>" "<task>"` on tmux socket `orbyte`.
- Hooks call `orbyte hooks claude-code <event>`; the daemon turns them into activity facts.
  Display status is derived from facts at read time and never stored.
- A reaper probes tmux every 5 s. A failed probe is recorded, never treated as a dead agent.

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
| `ORBYTE_JIRA_TOKEN` | | Atlassian API token |
| `ORBYTE_JIRA_JQL` | `labels = orbyte AND statusCategory != Done ...` | which tickets `jira ls` shows |
| `ORBYTE_JIRA_START_STATUS` | off | e.g. `In Progress`: move the ticket and comment when a Dev agent starts |

## Roadmap

| Phase | Goal | Status |
| --- | --- | --- |
| 0 · Foundations | Daemon, CLI, worktree per agent, Claude Code in tmux, hooks | Done |
| 1 · Jira to PR | Jira intake, Core planner you approve, PR via `gh`, CI failures routed back to the agent, SQLite | In progress (Jira intake done) |
| 2 · Crew + review | Parallel missions, Review agent, PR comments routed back, desktop app | Planned |
| 3 · Phone | Approve plans and merges from your phone, push notifications | Planned |
| 4 · QA hands | Preview environment per mission, QA agent writes and runs e2e tests, multi-repo missions | Planned |
| 5 · Launch | Installer, docs, demo | Planned |

Details and design rules: [PLAN.md](PLAN.md).

## Develop

```sh
go vet ./... && go test -race ./...
```

The code so far uses only the Go standard library. Tests that need tmux skip when it is missing.

## Acknowledgements

ORBYTE's architecture is informed by [agent-orchestrator](https://github.com/AgentWrapper/agent-orchestrator)
(Apache-2.0): durable facts with derived status, observe-then-reduce lifecycle, a thin CLI over a
loopback daemon. ORBYTE's code is written from scratch.

## License

[Apache-2.0](LICENSE)
