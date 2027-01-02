# Orbyte — project plan

Orbyte is a local daemon that takes a Jira ticket, lets **Core** (the orchestrator agent)
plan it, and hands the work around a named crew of Claude Code agents (Dev, QA, Review),
each in its own git worktree, until a tested PR is ready for your approval. Failures from CI,
QA and review are routed back to the agent that wrote the code.

Reference design: the open-source agent-orchestrator (Apache-2.0). Orbyte is written from
scratch; it borrows the architecture, not the code.

## Decisions

| Area | Decision |
| --- | --- |
| Platforms | macOS + Linux, one static Go binary |
| Agent | Claude Code only (adapter interface kept so more can come later) |
| Intake | Jira (JQL + label) |
| Code hosts | GitHub and GitLab (gitlab.com or self-hosted) for PRs/MRs and CI |
| Runtime | tmux session per agent (detached PTY host later) |
| Storage | Phase 0: JSON file behind `store.Store`. Phase 1: SQLite (WAL) + `change_log` triggers |
| API | Loopback HTTP on `127.0.0.1:7733`; CLI is a thin client |
| State dir | `~/.orbyte` only (override with `ORBYTE_DATA_DIR`) |
| UI | Desktop + mobile per the Orbyte design canvas: Mission board, Mission detail, Needs you |

## Vocabulary

- **Workspace**: a Jira board plus the repos it touches (replaces AO's "project").
- **Mission**: one Jira ticket moving through Plan → Dev → QA → PR → CI + review → Merge.
- **Crew member**: a named agent with a role. Default names: Dev = Forge, Anvil, Atlas;
  QA = Sentry, Probe; Review = Lens, Prism; Core is the orchestrator. Every name can be renamed.
- **In X's hands**: the crew member currently holding a mission.

## Rules borrowed from agent-orchestrator (load-bearing)

1. Never store display status; derive it from durable facts at read time.
2. A failed liveness probe is a fact, never proof that an agent died.
3. Never force-delete a worktree with uncommitted changes.
4. All state lives under `~/.orbyte`.
5. The daemon binds loopback only; mobile gets a separate authenticated listener.
6. The CLI is a thin HTTP client; all logic lives in the daemon.
7. Adapters depend only on `domain` and interfaces, never on core packages.
8. Files Orbyte writes into a worktree are excluded from git (`.git/info/exclude`).
9. Nudges are deduplicated by signature and never typed into a session waiting on you.

## Phases

Status (Dec 2026): **Phases 0–3 done**, Phase 4 planned, Phase 5 started. The SQLite store is
deliberately deferred (see Phase 1); it does not block anything.

| Phase | Weeks | Goal | Done when | Status |
| --- | --- | --- | --- | --- |
| 0 · Foundations | 1–2 | Daemon, CLI, worktree per mission, Claude Code in tmux, hooks report activity | `orbyte spawn --repo . "fix X"` runs Claude in its own worktree and `orbyte ls` shows live status | Done |
| 1 · MVP: Jira → PR | 3–5 | SQLite + CDC, Jira poller, Core plans tasks you approve, PR via `gh`, CI failures routed back | A labelled ticket becomes a green PR with no terminal work | Done |
| 2 · Crew + review | 6–8 | Parallel missions, Review agent, PR comments routed back, conflict rebase nudge, cost per mission, desktop UI | 3 tickets run in parallel; review fixes land unaided | Done |
| 3 · Phone | 9–10 | Authenticated mobile listener, ntfy push, approve plan/merge from phone | Ship a ticket without opening the laptop | Done |
| 4 · QA hands | 11–14 | Preview env per mission (docker compose), QA agent writes + runs e2e, multi-repo missions | A cross-repo feature merges with tests QA wrote | Planned |
| 5 · Launch | 15–16 | Installer, docs, demo video, metrics | A stranger installs it and ships a PR in 15 minutes | Started |

## Phase 0 checklist

- [x] Go module, stdlib only
- [x] `domain`: Session, Role, Activity, derived status
- [x] `store`: interface + JSON file store with atomic writes
- [x] `workspace`: git worktree create, refuse to remove when dirty
- [x] `runtime/tmux`: create, probe, send text, kill
- [x] `agent/claudecode`: launch command + hook install
- [x] `lifecycle`: hook events and probes → activity facts
- [x] `session`: spawn, rename, send, kill, crew name allocation
- [x] `daemon`: HTTP API + 5 s reaper loop
- [x] CLI: `start`, `spawn`, `ls`, `rename`, `send`, `attach`, `kill`, `hooks`
- [ ] Swap JSON store for SQLite (`modernc.org/sqlite`) on a machine with module access
- [ ] Try it daily on a real repo for a week; log what breaks

## Phase 1 checklist

- [x] Jira Cloud adapter: JQL search (guarded pagination), get, ADF to text, transition, comment
- [x] `orbyte jira ls`, `orbyte spawn --issue KEY` builds the prompt from the ticket
- [x] Opt-in: move ticket + comment when a Dev agent starts (`ORBYTE_JIRA_START_STATUS`)
- [ ] SQLite store + change_log triggers: deferred (Nov 2026). The JSON store is enough for one
      user and a few agents; revisit for history and analytics. Adding the driver means vendoring
      it, since the build workspace cannot verify module downloads.
- [x] Core planner: Core proposes a task plan (dev / qa / review with dependencies); you approve,
      ask for changes, or cancel; tasks start as their dependencies finish
- [x] SCM port with GitHub and GitLab adapters (GitLab self-hosted via `ORBYTE_GITLAB_URL`)
- [x] `orbyte pr open` (agent or user): push branch, open PR/MR, comment the link on Jira
- [x] Observer: poll PR/MR + CI every 30 s, CI failure log tail → same agent, once per failing commit
- [x] `ORBYTE_MAX_AGENTS` cap on worker agents (default 6, 0 = none; Core never counts)

## Repo layout

```
cmd/orbyte/            CLI entry (thin client + `start` runs the daemon)
internal/domain/       vocabulary, durable facts, status derivation
internal/store/        Store interface + JSON file store
internal/workspace/    git worktrees
internal/runtime/tmux/ tmux runtime
internal/agent/claudecode/ launch + hooks
internal/lifecycle/    the only writer of activity facts
internal/session/      spawn / rename / send / kill
internal/daemon/       HTTP API + reaper
internal/client/       HTTP client used by the CLI
internal/config/       data dir, address
```

## Phase 2 checklist

- [x] Review comments (GitHub) and unresolved MR threads (GitLab) → the owning agent, once each
- [x] Merge conflicts → rebase request once per head commit; status `merge_conflict`
- [x] Review agent: `orbyte review <dev>` on a copy of the Dev branch, findings sent with `orbyte send`
- [x] Optional auto-review when a Dev agent's PR/MR opens (`ORBYTE_AUTO_REVIEW=1`)
- [x] Desktop UI served by the daemon (`orbyte ui`): board, crew, live terminal, actions
- [x] Loopback API hardening: Host and Origin checks, JSON-only writes, CSP on the UI
- [x] Native macOS window: `desktop/macos` (Swift, WebKit), starts the daemon through a login shell
- [x] macOS app verified on a Mac (Swift 6.4, macOS 27, Apple silicon)
- [x] Tokens per agent and per mission, read from Claude Code transcripts (`ls`, UI)
- [x] QA hand-off: `orbyte qa <dev>` (and plan QA tasks) test the Dev branch and send failures to the Dev agent

## Phase 2 additions

- [x] Resident Core: one orchestrator agent the user talks to (`orbyte core`, Talk to Core in the app),
      driving workers through the orbyte CLI; never counts toward the agent cap
- [x] Core monitoring feed: batched "Orbyte update" messages on worker and plan changes, held while
      Core waits on the user
- [x] `orbyte peek <name>` to read any agent's terminal (used by Core)
- [x] Skip QA and/or Review per plan (`--skip`, `orbyte plan skip`, checkboxes in the app)
- [x] Needs-you with a reason: Claude's notification type and the tool and command it wants;
      answer permission prompts from the app
- [x] Reliable send (bracketed paste, Enter retried if the text is still in Claude's input box)
- [x] Per-agent history: messages and who sent them, hand-offs, PR, CI, review, conflicts
- [x] Mission page: pipeline, needs-you panel, hand-offs, cleaned terminal with a Claude-style prompt
- [x] PR/MR comments the agent-orchestrator way: one message per comment, gh/glab replies in the
      thread, resolved threads done, the PR author's in-thread replies ignored
- [x] Review agent posts findings on the PR as inline comments (`orbyte pr comment`)
- [x] Redesign (Geist, light and dark themes), Needs you list, fixed non-scrolling layout,
      Missions button and Core's own card
- [x] Archive, restore and delete agents; drag a Dev card onto QA or Review & CI
- [x] Settings page saved by the daemon (`~/.orbyte/settings.json`), shell variables win, no tokens
- [x] Translucent macOS window that follows the theme; restart from Settings
- [x] Linux app: `orbyte app` (Chromium app window, daemon started through the login shell),
      `orbyte install-app` (menu entry, icon, optional autostart); in-place daemon restart
- [x] Right repository: plans and agents refuse a checkout of a different repo than the ticket
      links to; repo picker of known checkouts; agent folders resolve to the main checkout
- [x] Chat view beside the terminal, read from the agent's Claude Code transcript
- [x] Hand-offs reuse the QA or Review agent already on the work (`--new` for another)
- [x] Core memory: resumes its last conversation (`--fresh` to skip), `orbyte history <agent>`,
      routes follow-ups to the agent that had the ticket, branch or PR

## Added in Nov 2026

Sign-off and pipeline
- [x] Sign-off: a finished Dev's summary, commits and files wait for your approval before QA,
      Review and the PR (`signOff`, on by default); approve, send back with a note, or skip steps
- [x] Re-review when a Dev pushes after review; review summary dialog with tables and file list
- [x] A repo without CI is ready to merge once you signed off
- [x] A plan's Dev closing after your approval no longer fails the plan; failed plans say why
- [x] Claude Code startup menus (folder trust, MCP servers) detected and answerable from the app;
      trust recorded per worktree so agents do not stall at "Starting"

Jira
- [x] Two-way sync (`jira.sync`, on by default): comments for approved plans, sign-offs, PRs and
      merges; status moves on start, PR opened and merge; people's ticket comments and description
      edits go to the Dev agent; you are told when a ticket is closed while an agent is on it

Core
- [x] Crew updates are held and attached to your next message (live mode optional, `coreLive`)
- [x] Core is told Orbyte's own code and settings are not its work

Desktop
- [x] Pull requests page grouped by what each PR/MR needs, ready-to-merge count in the sidebar
- [x] Chat: your message shows at once, incremental rendering; agents' and Orbyte's messages are
      marked as theirs
- [x] Quieter alerts: none while the window is in front; with live Core updates an agent's
      question waits 45 s for Core
- [x] Notification test button; settings worded for this computer's OS
- [x] macOS `build.sh` installs the app and removes older copies

Phone
- [x] Native iOS app (SwiftUI): Inbox, Crew grouped by project, PRs, plan and sign-off review,
      appearance setting, background checks with local notifications, built in CI with UI tests
- [x] Linux pairing: only reachable addresses offered (Wi-Fi, Ethernet, Tailscale), firewall hint

Name
- [x] Renamed ORBYTE → Orbyte; site at getorbyte.dev

## Still open (Dec 2026)

Phase 0–2
- [ ] A week of daily use on real repos; fix what breaks (in progress)
- [ ] Verify on a Mac: translucent window, Restart from Settings, 960x600 minimum size
- [ ] Verify against real Claude Code: the input-box Enter retry, gh replies in PR threads
- [x] Automatic Jira intake (opt-in): new tickets matching the JQL go to Core to plan
- [x] CI for Orbyte itself (gofmt, go vet, go test -race on Linux and macOS)
- [ ] SQLite store (deferred; JSON is enough for one person)
- [ ] From the redesign canvas, not built: search, filters, list view, Activity, Pause,
      Tests and Diff tabs

Phase 3 · Phone
- [x] Desktop notifications when something needs you (macOS and Linux)
- [x] Remote access: a second, authenticated listener (pairing code, token), reachable over
      Tailscale or similar; the loopback API stays as it is
- [x] Phone screens from the canvas (Inbox, Mission, Plan; merge opens the PR) on that listener
- [x] Push notifications (ntfy) for needs-you, plans to review, ready-to-merge and stopped agents
- [x] Approve plans, answer permission prompts and open the merge from the phone
- [x] Pairing by QR code (encoder built in); native iPhone app (`ios/Orbyte`, SwiftUI): QR
      scanner, several computers, tokens in the Keychain
- [x] iPhone app built in CI (simulator, UI tests) and run on a device
- [ ] Instant pushes in the iPhone app itself (needs a paid Apple Developer account and a small
      encrypted relay); until then, instant alerts go through ntfy

Phase 4 · QA hands
- [ ] Preview environment per mission (docker compose, a free port per mission, torn down on merge)
- [ ] QA agent runs e2e tests against the preview and posts results on the PR
- [ ] Tests and Diff tabs on the mission page
- [ ] Multi-repo missions (one ticket, PRs in several repos, merged together)

Phase 5 · Launch
- [x] Release builds (macOS and Linux, amd64 and arm64) on every `v*` tag
- [ ] Homebrew tap
- [ ] Signed and notarized Mac app (needs an Apple Developer ID)
- [ ] `orbyte doctor`: checks tmux, Claude Code, trust setup, gh/glab, Jira
- [ ] First-run guide in the app; docs site; demo video; anonymous opt-in metrics
- [ ] Mac app in the release (today releases ship the `orbyte` binary only)

Next (positioning: the SDLC pipeline for Jira + GitLab teams)
- [x] Diff viewer in the sign-off with line notes sent back as "ask for changes"
- [x] Agents carry on after a usage limit resets, or after a restart cut them off
- [ ] Audit trail of approvals, permissions and hand-offs, exportable
- [ ] Per-repo pipeline rules (`.orbyte.yml`): required QA/Review, skips
- [ ] Delivery metrics: ticket-to-merge time, cost per ticket, send-back rate
- [ ] Codex as a second agent
