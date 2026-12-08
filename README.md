<p align="center">
  <img src="assets/logo.svg" alt="Orbyte logo" width="128" height="128">
</p>

<h1 align="center">Orbyte</h1>

<p align="center"><b>Hand off the ticket. Merge the tested PR.</b></p>

<p align="center">
  A local crew of named Claude Code and Codex agents (Dev, QA, Review) that takes a Jira ticket<br>
  to a tested GitHub or GitLab pull request, each in its own git worktree, while you approve from your laptop or phone.
</p>

<p align="center"><a href="https://getorbyte.dev"><b>getorbyte.dev</b></a></p>

<p align="center">
  <a href="LICENSE"><img alt="license" src="https://img.shields.io/badge/license-Apache--2.0-8B7CFF"></a>
  <img alt="Go" src="https://img.shields.io/badge/Go-1.24%2B-4EA8FF">
  <img alt="platforms" src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux-3DDC97">
  <img alt="agents" src="https://img.shields.io/badge/agents-Claude%20Code%20%7C%20Codex-FFB547">
  <img alt="code hosts" src="https://img.shields.io/badge/code%20host-GitHub%20%7C%20GitLab-8A93A6">
  <a href="https://github.com/yashsrivastavv/orbyte/releases/latest"><img alt="latest release" src="https://img.shields.io/github/v/release/yashsrivastavv/orbyte?color=C9A2FF"></a>
  <a href="https://github.com/yashsrivastavv/orbyte/stargazers"><img alt="GitHub stars" src="https://img.shields.io/github/stars/yashsrivastavv/orbyte?style=social"></a>
</p>

<p align="center">
  <a href="#quick-start"><b>Quick start</b></a> ·
  <a href="#jira">Jira setup</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#roadmap">Roadmap</a> ·
  <a href="PLAN.md">Plan</a>
</p>

<p align="center">
  <img src="assets/ui-board.png" alt="Orbyte missions board in the dark theme: Core in the sidebar, a Needs you list with a PR to merge, a plan to review and a permission request, then Jira missions in Planning, Dev, QA, Review and CI, Ready to merge and Done" width="100%">
</p>
<p align="center"><sub>The missions board in <code>orbyte ui</code> (<a href="assets/ui-board-light.png">light theme</a>). Every mission, whose hands it is in, and what needs you.</sub></p>

## Why Orbyte

**Every task is in someone's hands.** Agents have names and roles: Forge and Anvil write code, Sentry
tests it, Lens reviews it. The board says "In Sentry's hands", not "worker 3". Rename any of them.

**Jira in, pull request out.** Label a ticket, and Orbyte builds the agent's task from its summary and
description, opens the PR or MR on GitHub or GitLab (self-hosted too), and links it on the ticket.

**Failures go back to whoever wrote the code.** A red CI run, a QA finding, a review comment or a merge
conflict goes to the agent that wrote the code, with the log or the comment attached, without you
copying anything. It fixes it, replies in the PR thread and resolves it.

**Talk to one agent.** Core, the orchestrator, plans tickets, starts and instructs the crew, and tells
you only what needs you. It remembers your conversation across restarts and sends follow-ups to the
agent that already did the work.

**Your code stays safe.** Every agent works in its own git worktree and branch. Orbyte never deletes a
worktree with uncommitted changes and never types into an agent that is waiting for you.

**One list of what needs you, on your phone too.** Plans to approve, permission requests and PRs to
merge land in one "Needs you" list, with desktop and phone notifications when something new arrives.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="assets/ui-iphone-light.png">
    <img src="assets/ui-iphone.png" alt="The Orbyte iPhone app, four screens: Needs you with Bolt's permission request, Core's plan for PAY-151 and Forge's PR ready to merge; Bolt's conversation with tool calls and a permission bar; the plan's tasks with Approve and start; and the crew with each agent's status" width="100%">
  </picture>
</p>
<p align="center"><sub>The iPhone app: what needs you, answering a permission prompt in an agent's conversation, approving a plan, and the crew.</sub></p>

<p align="center">
  <img src="assets/ui-mission.png" alt="Mission PAY-147 in the dark theme: Anvil's live Claude Code terminal fixing a failing CI run, the pipeline from Plan to Merge with CI failing and sent back, and the hand-offs between Anvil, Lens and Orbyte" width="100%">
</p>
<p align="center"><sub>A mission: the pipeline, every hand-off between agents, and the live terminal of whoever holds it. Here Orbyte sent Anvil the failing CI log and Anvil is fixing it.</sub></p>

## What works today

| Area | What you get |
| --- | --- |
| Crew | Named agents per role (Forge, Anvil for Dev; Sentry for QA; Lens for Review); rename any of them |
| Isolation | One git worktree and `orbyte/<id>` branch per agent; worktrees with uncommitted changes are never deleted |
| Runtime | Claude Code in its own tmux session, started with a role prompt (QA tests and reports, Dev implements) |
| Live status | Claude Code hooks report `working`, `needs_input`, `idle`; a reaper watches for exited agents |
| Jira | Import tickets by JQL or search, plan or start one in a click, optionally move the ticket and comment |
| Right repository | The repo picker preselects the checkout a ticket links to; planning a ticket in a different repository is refused |
| PRs and MRs | GitHub and GitLab (gitlab.com or self-hosted): the agent runs `orbyte pr open`, Orbyte pushes and opens it, links it on the Jira ticket |
| CI feedback | Every 30 s Orbyte checks CI; a failure goes to the agent that wrote the code, with the job's log tail, once per failure |
| Review feedback | New PR/MR comments go to the agent that wrote the code, one at a time; it fixes, replies in the thread and resolves it with gh or glab; merge conflicts trigger a rebase request |
| Core, the orchestrator | One permanent agent you talk to (`orbyte core "…"` or Talk to Core in the app). It starts, instructs and hands off workers through the `orbyte` CLI, and Orbyte tells it whenever a worker needs input, fails CI, finishes, gets a green PR or merges. It resumes its conversation after a restart and routes follow-ups to the agent that had the work |
| Core planner | `orbyte plan start --issue PAY-142`: Core reads the ticket and code and proposes Dev, QA and Review tasks; nothing starts until you approve; each task starts when the ones it depends on are done |
| Your sign-off | When a Dev agent finishes, Needs you shows its own summary, its commits and the files it changed. Approve and choose QA, Review or both, or ask for changes with a note; nothing goes to QA or Review before you approve (in a plan, approving lets the plan carry on). Turn it off in Settings › Agents (`ORBYTE_SIGN_OFF=0`) |
| QA and Review agents | `orbyte qa Forge` and `orbyte review Forge` start an agent on Forge's branch that sends its findings to Forge (`ORBYTE_AUTO_REVIEW=1` reviews every new PR) |
| Usage and cost | Tokens and API-equivalent cost per day, project, mission, agent, model and role (**Usage** page, `GET /api/v1/usage?days=30`), read from each agent's Claude Code transcript |
| Desktop UI | `orbyte ui` (or the macOS app) opens the mission board: every agent by column, a Needs you list, drag a card to QA or Review, each agent's live terminal or the same session as a chat, message, rename, stop, archive, open PR; light and dark themes |
| Settings | Agent limit, model per role, Jira, code hosts and per-repository defaults in the app; secrets stay in your shell |
| Control | `send` a message, `attach` to watch or take over, `kill` to stop |

<p align="center"><img src="assets/ui-signoff.png" alt="Sign-off: the Dev agent's summary, commits and changed files, waiting for your approval" width="900"></p>

## Install

Orbyte needs git, tmux and [Claude Code](https://docs.claude.com/en/docs/claude-code) (`claude` on
your PATH, signed in). For pull requests: the GitHub CLI (`gh`) or `glab`.

**Quickest, on macOS or Linux:** run this in Terminal.

```sh
curl -fsSL https://github.com/yashsrivastavv/orbyte/releases/latest/download/install.sh | sh
```

It downloads the latest release, checks it against the release's `SHA256SUMS`, and installs it: the
app in Applications and `orbyte` in Terminal on a Mac, the `.deb` on Debian/Ubuntu (it asks for your
password), or the binary in `~/.local/bin` elsewhere. On a Mac this also avoids the "Apple could not
verify Orbyte" warning a browser download gets, because the app is not notarized yet.

Or download a file yourself:

| | Download | Then |
| --- | --- | --- |
| **macOS** 12+ (Apple silicon and Intel) | [Orbyte.dmg](https://github.com/yashsrivastavv/orbyte/releases/latest/download/Orbyte.dmg) | Open it, drag Orbyte to Applications. `brew install tmux` if you do not have it. |
| **Debian / Ubuntu** (x86-64) | [orbyte_amd64.deb](https://github.com/yashsrivastavv/orbyte/releases/latest/download/orbyte_amd64.deb) | `sudo apt install ./orbyte_amd64.deb` (installs tmux and git too) |
| **Debian / Ubuntu** (ARM64) | [orbyte_arm64.deb](https://github.com/yashsrivastavv/orbyte/releases/latest/download/orbyte_arm64.deb) | `sudo apt install ./orbyte_arm64.deb` |
| Other Linux | [Releases](https://github.com/yashsrivastavv/orbyte/releases/latest) | Unpack `orbyte_*_linux_*.tar.gz`, put `orbyte` on your PATH, run `orbyte install-app` |

**macOS, first open after a browser download:** the app is not notarized yet (that needs a paid
Apple Developer ID), so macOS says it "could not verify Orbyte". Click **Done**, open System Settings ›
Privacy & Security, scroll down and click **Open Anyway** (once). Or run
`xattr -dr com.apple.quarantine /Applications/Orbyte.app`. The installer above and in-app updates
never hit this.
The app carries its own `orbyte`; for the command in Terminal too, choose **Orbyte › Install
Command Line Tool…**.

**Linux:** open Orbyte from your app menu, or run `orbyte app`. The package gives Orbyte its own window (GTK and WebKitGTK, installed with it). Without the package, `orbyte app` uses Chrome or Chromium's app mode if you have one, and otherwise opens a browser tab.

**Updates:** Orbyte checks GitHub for a new release when it starts, every hour and when you open Settings (turn it off in
Settings › Updates, or `ORBYTE_UPDATE_CHECK=0`). When one is out, the sidebar shows **Update to …**;
**Update and restart** downloads it, checks it against the release's `SHA256SUMS`, puts it in place
while Orbyte keeps running, then restarts into it. Running agents keep working, and if anything
fails, or you cancel the password prompt the Debian package asks for, the current version keeps
running. Builds from source are not replaced: update those with `git pull` and `go build`.

## Quick start

To build from source instead: Go 1.24+ (older Go builds binaries that macOS 26 refuses to start).

```sh
git clone https://github.com/yashsrivastavv/orbyte.git
cd orbyte
go build -o bin/orbyte ./cmd/orbyte
sudo ln -sf "$PWD/bin/orbyte" /usr/local/bin/orbyte   # or add bin/ to your PATH

orbyte setup                      # once: checks tools, opens Claude Code to sign in
orbyte start                      # terminal 1: the daemon (foreground)
```

`orbyte setup` opens Claude Code once in `~/.orbyte/worktrees` so you can sign in; accept the
trust prompt and type `/exit`. After that, Orbyte marks each worktree it creates as trusted in
Claude Code's config (`~/.claude.json`, or `$CLAUDE_CONFIG_DIR/.claude.json`), just as choosing
"Yes, I trust this folder" would, so agents don't stop at that prompt. Claude Code doesn't
reliably carry trust from a parent folder down to new subfolders, so this is done per worktree.
It only touches worktrees Orbyte made for repositories you chose, and keeps every other setting.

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

Label tickets `orbyte` in Jira, or use any JQL in Settings. In the app, **Import from Jira** lists them
and searches by key or words; each can be planned with Core or started directly.

<p align="center">
  <img src="assets/ui-jira.png" alt="Import from Jira dialog: a search box, the JQL in use, and four PAY tickets with Plan with Core and Start agent buttons" width="80%">
</p>

From the CLI:

```sh
orbyte jira ls                                   # open tickets labelled "orbyte"
orbyte spawn --issue PAY-142 "keep the public API unchanged"
orbyte spawn --issue PAY-142 --role qa
```

**Planning new tickets automatically.** Turn on **Plan new tickets** in Settings › Jira (or
`ORBYTE_JIRA_AUTO_PLAN=1`). Every few minutes Orbyte looks at the tickets your JQL matches; each one
that appeared since you turned it on goes to Core, which plans it in the right repository and asks
you when it cannot tell which. Without Core running, Orbyte plans it itself when exactly one checkout
on this computer is the repository the ticket links to, and otherwise notifies you that it needs a
repository. Tickets already there when you turn it on are left alone, each ticket is taken once,
and every plan still waits for your approval.

The agent's task is built from the ticket's summary, link and description, plus your note.

**Two-way sync.** With **Keep Jira in sync** on (Settings › Jira, on by default; `ORBYTE_JIRA_SYNC=0`
turns it off), the ticket and the crew stay in step:

| Where | What happens |
| --- | --- |
| Jira gets | A comment when you approve a plan (its summary and tasks), when a Dev starts (its branch), when you sign off (the agent's summary and every file it changed), when its PR/MR opens, and when it merges |
| Jira moves | To the status you set for each step: **When a Dev starts** (`ORBYTE_JIRA_START_STATUS`), **When a PR opens** (`ORBYTE_JIRA_REVIEW_STATUS`), **When merged** (`ORBYTE_JIRA_DONE_STATUS`). Empty leaves the status alone |
| The agent gets | Every comment a person adds to its ticket, and the new description when the ticket is edited, typed in as a message from "Jira" as soon as it is not waiting on you |
| You get | A notification when someone moves a ticket to a done status while an agent is still on it |

Orbyte's own comments start with "Orbyte", so they are never sent back to the agent. Turning sync on
or restarting Orbyte never replays old comments, and these settings take effect without a restart.

## Desktop UI

```sh
orbyte ui          # opens http://127.0.0.1:7733 in your browser
```

<p align="center">
  <img src="assets/ui-board.png" alt="Orbyte missions board in dark theme: a Needs you list with a merge, a permission request and a plan review, then columns for Planning, Dev, QA, Review and CI, and Ready to merge" width="100%">
</p>
<p align="center"><sub>Screenshots use stand-in agents and a sample Jira project. <a href="assets/ui-board-light.png">Light theme</a>.</sub></p>

Everything waiting on you sits in one **Needs you** list at the top: permission requests you can allow or deny
in place, plans to review, and PRs ready to merge. The **Light / Dark** switch at the bottom of the sidebar
changes the theme; Orbyte follows your system setting until you pick one.

Drag a Dev card onto **QA** to hand its work to a QA agent, or onto **Review & CI** to start a review
(the same as Hand to QA and Start review in the mission's menu). If a QA or Review agent is already on
that work, it is asked to look again rather than a second one starting (`orbyte qa Forge --new` starts
another on purpose), and letting go of a card in its own column does nothing. QA and Review cards say
whose work they check ("Testing Forge's work"). Finished agents can be archived, one
at a time from the mission's menu or all at once with **Archive all** on the Done column; **Archived**
in the sidebar lists them to restore or delete. Deleting removes an agent's history from Orbyte for
good; its git branch stays. From the CLI: `orbyte archive`, `orbyte unarchive`, `orbyte rm
[--rm-worktree]` and `orbyte ls --archived`.

Click a card to open its mission: whose hands it is in, the pipeline from plan to merge, every hand-off and message (and who sent it), and the agent's terminal with Claude Code's chrome stripped out. When an agent needs you, the page says exactly what for, such as `Wants to use Bash: make migrate-up`, with buttons that answer Claude's permission menu. Claude finishing a turn and sitting at its prompt does not count as needing you.

<p align="center">
  <img src="assets/ui-mission.png" alt="Mission PAY-147: Anvil's live terminal fixing a failing CI run, the pipeline and the hand-offs" width="100%">
</p>

### Terminal and Chat views

Each agent's panel has two views of the same running Claude Code session. **Terminal** is the live
screen, as in Claude Code. **Chat** reads the session's transcript and shows it like the Claude app:
the task, every message (labelled You, Orbyte or the agent that sent it), Claude's replies, and
each tool call as one line you can open for its output. Switching is instant and changes nothing in
the agent; the app remembers which view you use. Pickers such as `/model` and permission menus are
answered with the buttons under either view.

<p align="center">
  <img src="assets/ui-chat.png" alt="Anvil's mission in the Chat view, light theme: Anvil's replies, an Orbyte message with the failing CI log, and Ran and Edited tool lines" width="100%">
</p>

### Typing to an agent

The prompt under each agent's live terminal works like Claude Code's own: type a message, or a
`/` command such as `/model` or `/compact`. While Claude has a menu open, your arrow keys, Enter,
Esc, Tab, digits and `s` go straight to it. In Claude Code's `/model` picker, Enter also saves the
model as your default for every new Claude Code session; press `s` to change only that agent.

From the CLI, `orbyte spawn --model sonnet "..."` picks a model at start (`ORBYTE_MODEL` and
`ORBYTE_MODEL_<ROLE>` set defaults), and `orbyte model Forge haiku` restarts an agent on another
model with its conversation kept. Both use `--model`, so your own default is untouched.

### macOS app

```sh
desktop/macos/build.sh      # needs Xcode or its Command Line Tools
```

The script builds the app, quits it if it is open, removes any older copy (including one named
`ORBYTE.app`), installs it in `/Applications` and opens it, so there is only ever one Orbyte in
Spotlight and the Dock. Run it again after `git pull` to update. Add `--no-open` to install
without opening.

Orbyte.app is a native window around the board. If the daemon is not running, it starts it through
a login shell, so your `~/.zshrc` settings (tokens, Jira, GitLab URL) apply; the daemon's log goes
to `~/.orbyte/app-daemon.log`. Closing the window leaves the daemon and the agents running.
The window is translucent, with macOS's sidebar material behind the sidebar, and follows the
Light / Dark switch. With Reduce transparency on (System Settings › Accessibility › Display) it is
solid. Drag the window by its top edge.

### Linux app

```sh
orbyte install-app                # adds Orbyte to your app menu and dock (--autostart: open at login)
orbyte app                        # or open it from the terminal
```

`orbyte app` opens the board in a window of its own, using Chrome, Chromium, Brave, Edge or Vivaldi
in app mode with a separate profile, so it has no tabs or address bar and groups under Orbyte's icon
(`--browser` picks one; without any of them it opens your default browser). Like the Mac app, it
starts the daemon through your login shell when it is not running, so tokens exported in `~/.bashrc`
or `~/.zshrc` apply; the log goes to `~/.orbyte/app-daemon.log`. `orbyte install-app --remove` takes
it out of the menu.

**Restart** in Settings restarts the daemon in place on every platform: same binary and environment,
settings read again, agents untouched.

The board updates live. Columns follow the work: Planning, Dev, QA, Review & CI, Ready to merge, Done.
Click a card to see the agent's live terminal, message it, rename it, open its PR or MR, start a
review, or stop it. The UI is served by the daemon on loopback only and refuses requests from other
websites.

## Talking to Core

<p align="center">
  <img src="assets/ui-core.png" alt="Core's page in the Chat view: the user asks Core to plan PAY-151, Core checks the crew with orbyte ls, starts the plan, and reports the plan, a permission request and a PR ready to merge" width="100%">
</p>

```sh
orbyte core start                                       # or: Talk to Core in the app
orbyte core "Plan PAY-151 in ~/code/payments-api, skip QA, start when the plan has one dev task"
orbyte core "What is Anvil stuck on?"
orbyte peek Core                                        # Core's latest replies
```

Core is a Claude Code agent that never writes code. It runs the crew with the same `orbyte`
commands you have. Its chat stays a conversation with you: what changed in the crew since your
last message (a worker needs input, fails CI, gets review comments or conflicts, finishes a turn,
has a green PR, merges or exits, a plan is proposed or done) goes to Core along with your next
message, and the chat shows it as one collapsed line above your words. Meanwhile Orbyte handles
the routine reactions itself, as Agent Orchestrator does: CI failures and review comments go
straight to the Dev agent, and once the Dev pushes fixes and finishes its turn (and you sign off on
them), the PR goes back to its Review agent for another look. Anything that needs you reaches you as an alert and in Needs you.
To have Core told about every change as it happens and react on its own (more tokens), turn on
Settings › Agents › Live crew updates in Core's chat (`ORBYTE_CORE_LIVE=1`). Core does not count
toward `ORBYTE_MAX_AGENTS`; `ORBYTE_CORE=1` starts it with the daemon.

**Core remembers.** When Core restarts it resumes its last conversation, so it still knows what you
asked and decided (`orbyte core start --fresh` starts it with none). Before starting work it checks
whether an agent already has that ticket, branch or PR: a running one gets your request with
`orbyte send`; for a stopped one, Core reads its conversation with `orbyte history <name>` and passes
what it did on to the new agent. You can read any agent's conversation the same way:

```sh
orbyte history Anvil --last 20     # its task, messages, replies and the tools it ran
```

## Planning with Core

<table>
  <tr>
    <td width="50%"><img src="assets/ui-repo.png" alt="Plan with Core dialog: Jira ticket PAY-151, the repository picker preselecting payments-api because the ticket links to github.com/acme/payments-api"></td>
    <td width="50%"><img src="assets/ui-plan.png" alt="Core's plan for PAY-151: a Dev task, a QA task and a Review task, with buttons to send feedback, skip QA or review, cancel, or approve and start"></td>
  </tr>
  <tr>
    <td align="center"><sub>Start a plan: the repository the ticket links to is picked for you</sub></td>
    <td align="center"><sub>Review it: nothing starts until you approve</sub></td>
  </tr>
</table>

```sh
orbyte plan start --issue PAY-142            # or: orbyte plan start "describe the work"
orbyte plan show PAY-142                     # Core's proposal: tasks, roles, order
orbyte plan revise PAY-142 "split the migration into its own task"
orbyte plan skip PAY-142 qa                  # leave QA out (or start with --skip qa,review)
orbyte plan approve PAY-142                  # Core stops; Dev starts; QA and Review follow
```

A planner (a Claude Code agent told not to write code) reads the ticket and the repository, then
submits a plan of up to 8 tasks. QA and Review are optional per mission: skip them when you start
the plan or before you approve it. Each QA or Review task must follow a Dev task, and it checks that
Dev task's branch. You can approve it, ask for changes, or cancel it from the CLI or from the
Planning column in `orbyte ui`. A Dev task is done when its PR or MR is green; QA and Review tasks
are done when they have reported to the Dev agent.

**Which repository.** Every plan and agent runs in the repository you pick (`--repo`, or the
Repository picker in the app, which lists the checkouts Orbyte has used and the ones in Settings).
If the Jira ticket links to a GitHub or GitLab repository, the picker preselects your checkout of
it, and Orbyte refuses to plan the ticket in a checkout of a different repository: it names the
right checkout, or tells you to clone it first. `orbyte repos --issue KAN-1` shows the same from
the CLI; `--force` (or "Use this repository anyway") overrides it. Core always passes `--repo`,
and a path inside an agent's worktree resolves to the main checkout it belongs to.

## Review agent and review feedback

```sh
orbyte review Forge "focus on retry limits"   # Lens reviews Forge's branch and messages Forge
```

Review findings live on the PR or MR, like a person's review: the Review agent posts each one with
`orbyte pr comment <dev> --file <path> --line <n> "..."` (an inline comment on that line of the
diff) and closes with `orbyte pr comment <dev> --summary "..."`. Before the Dev agent has opened its
PR, the same commands deliver to its terminal.

Comments reach the agent that owns the branch the way agent-orchestrator does it: as soon as Orbyte
sees one (it checks every 30s), one message per comment, including mid-step (Claude Code queues it
for the next turn). Only an agent that is waiting on you, or still starting, has comments held until
it is free. Orbyte reads unresolved review threads and change requests on GitHub, and unresolved
threads and plain comments on GitLab; comments in GitHub's Conversation tab are not read.

Each message carries the `gh` or `glab` commands for that comment's thread. The agent makes the
change, pushes, replies inside the thread and resolves it; a question gets an answer and stays open
for you. A resolved thread is done. Agents post with your account, so replies by the PR's author
inside a thread are taken as the agent's and are not forwarded (your own follow-up replies in a
thread included; start a new comment for new feedback). Agents need `gh` and, for GitLab, `glab`
installed and logged in (`glab auth login --hostname gitlab.yourco.com` for self-hosted GitLab).
If the PR or MR has merge conflicts, the agent is asked to rebase.

## Pull requests, merge requests and CI

Give Orbyte a token for your code host (add these to `~/.zshrc` on macOS, `~/.bashrc` on Linux):

```sh
# GitLab, self-hosted or gitlab.com (token scope: api)
export ORBYTE_GITLAB_URL=https://gitlab.your-company.com
export ORBYTE_GITLAB_TOKEN=glpat-...

# GitHub (fine-grained token: Contents, Pull requests: read/write; Checks, Actions: read)
export ORBYTE_GITHUB_TOKEN=github_pat_...
```

The repo's `origin` remote decides which one is used. Dev agents are told to run `orbyte pr open`
when their tests pass; you can also run it yourself:

```sh
orbyte pr open Forge            # push orbyte/<id> and open a PR or MR, titled "PAY-142: <first commit>"
orbyte pr open Forge --draft --base develop
orbyte ls                       # STATUS shows ci_pending, ci_failed, pr_ready or merged; PR shows #482 or !7
```

When CI fails, the agent that owns the branch receives a message like this, once per failing commit:

```
CI is failing on your MR #7 (https://gitlab.your-company.com/pay/api/-/merge_requests/7).

Failed: test:unit
Log tail:
--- FAIL: TestRefund (0.00s)
    refund_test.go:42: got 33.33 want 33.34

Find the cause from the log above, fix it, run the tests locally, then commit and push.
```

It is never sent to an agent that is waiting on you (a permission prompt, a question), and jobs
marked `allow_failure` or cancelled checks do not count as failures.

A repo with no pipeline at all is ready to merge once you have signed off on the Dev's work and
nothing was pushed after your approval; with sign-off off, an open PR without CI stays "in review"
until you merge it yourself. The PR/MR description carries the full task the agent was given.

**Pull requests** in the desktop sidebar lists every PR and MR the crew opened, grouped as Ready to
merge, Needs fixing (failing CI or conflicts), In review, Merged and Closed, with a project filter
and a button to open it on GitHub or GitLab. The number beside it counts what is ready to merge.
The phone app has the same list in its PRs tab.

<p align="center"><img src="assets/ui-prs.png" alt="Pull requests page grouped by Ready to merge, Needs fixing and In review" width="900"></p>

## Codex agents

Dev, QA and Review agents can run on OpenAI's [Codex CLI](https://developers.openai.com/codex) instead of
Claude Code, so one crew can mix both. Install and sign in once:

```sh
npm i -g @openai/codex && codex login
```

Then pick it per role in **Settings › Agents › Coding agent**, or for one agent:

```sh
orbyte spawn --agent codex --repo ~/code/api "Add rate limiting to /login"
```

Codex agents get the same role instructions, worktree, PR flow, needs-you alerts, Chat view and usage as
Claude agents. Orbyte passes its hooks on the command line and marks each worktree as trusted in
`~/.codex/config.toml`, so nothing is written into your repository. If a repository brings Codex hooks of
its own, Orbyte leaves Codex's hook review on and says so in the agent's history. Core always runs on
Claude Code. `ORBYTE_CODEX_MODEL` (or Settings) picks the Codex model; `ORBYTE_AGENT_DEV`, `_QA` and
`_REVIEW` set the agent per role from the shell.

## How it works

```
 CLI / desktop / phone ──HTTP──▶  daemon (127.0.0.1:7733)
                                    ├─ session manager ─▶ git worktree + tmux + claude
                                    ├─ lifecycle  ◀── Claude Code hooks, reaper probes
                                    ├─ observer (30 s) ──▶ GitHub / GitLab: PRs, CI, job logs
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

## Phone

The phone app answers agents, reviews plans and opens merges without the laptop. It is a second,
separate listener on an address of your private network; the loopback API stays as it is.

1. Put the computer and phone on the same [Tailscale](https://tailscale.com) network (best: traffic
   is encrypted and the address is reachable anywhere) or the same Wi-Fi.
2. Open Settings › Phone. It lists this computer's Tailscale and Wi-Fi addresses: press
   **Turn on and pair** next to the one your phone can reach. The phone app starts at once, with no
   restart, and a QR code appears. You can also type another address, or set `ORBYTE_REMOTE_ADDR`.
   It never listens on `0.0.0.0`.
3. Scan the QR code with the Orbyte app for iPhone or Android (below), or with the phone's camera to open the
   phone app in the browser, then add it to your home screen. The link and the code are shown too.
   **Pair a phone** shows a new code later; **Turn off** stops the listener.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="assets/ui-phone-setup-light.png">
    <img src="assets/ui-phone-setup.png" alt="Settings › Phone with the phone app off: this computer's Tailscale address 100.101.45.12:7734 and Wi-Fi address 192.168.29.227:7734, each with a Turn on and pair button" width="49%">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="assets/ui-phone-pair-light.png">
    <img src="assets/ui-phone-pair.png" alt="Settings › Phone after Turn on and pair: the phone app is on at http://100.101.45.12:7734 and a QR code, the pairing link and the code K7QM-4WZP are shown" width="49%">
  </picture>
</p>
<p align="center"><sub>Settings › Phone: pick an address and press <b>Turn on and pair</b>, then scan the QR code.</sub></p>

**Android app.** `android/` is a native Kotlin and Jetpack Compose app with the same screens: the
Inbox with Allow, Always and Deny in place, the crew, each agent's conversation with a message box,
sign-offs, plans to approve or revise, and pull requests grouped by what they need. Pair it by
scanning the same QR code. It checks in every 15 minutes in the background and notifies you of
anything new (add ntfy for instant alerts). Every release attaches **orbyte-android.apk**, signed
with one key, and the app updates itself from Settings › Updates after checking the download against
the release's SHA256SUMS. Maintainers: run `scripts/android-keystore.sh` once to create that key and
store it as GitHub secrets.

**iPhone app.** `ios/Orbyte` is a native SwiftUI app: what needs you with Allow and Deny in place,
the crew by project, each agent's conversation, plans to approve, and a Pull requests tab (ready to
merge, needs fixing, in review, merged) for every PR and MR the crew opened. It pairs by scanning that QR code, keeps
each computer's device token in the Keychain, and switches between your paired computers.
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="assets/ui-iphone-pair-light.png">
    <img src="assets/ui-iphone-pair.png" alt="The iPhone app's pairing screen scanning the QR code, Settings with three paired computers, and the switcher menu at the top of Needs you" width="72%">
  </picture>
</p>

Build it with Xcode and XcodeGen (`ios/Orbyte/build.sh`); see [ios/Orbyte/README.md](ios/Orbyte/README.md).
For HTTPS, which iOS prefers, put Tailscale Serve in front: turn the phone app on at `127.0.0.1:7734`,
run `tailscale serve --bg 7734`, and set **Phone URL** (`ORBYTE_PHONE_URL`) to the
`https://<computer>.<tailnet>.ts.net` address it gives you.

Every request from the phone needs the device cookie it got when pairing; a code works once, for 10
minutes, and is spent after five wrong guesses. Settings lists paired phones and removes them. The
phone can only see what needs you and the crew, read agents' conversations, answer permission
prompts, message an agent, and approve or revise a plan; merging opens the PR on GitHub or GitLab.
On plain Wi-Fi the connection is not encrypted, so prefer Tailscale.

## Notifications

Orbyte tells you when an agent needs you (with what it wants, such as `Wants to use Bash: make
migrate-up`), when a plan is ready for review, when a PR is ready to merge or merged, and when an
agent stops by itself. Nothing is repeated, and starting the daemon never replays old news.

Orbyte stays quiet when you are already looking: while the Orbyte window (or its browser tab) is in
front, no desktop or phone notification is sent. When Core watches the crew live (Settings › Core,
`ORBYTE_CORE_LIVE=1`), an agent's question waits 45 seconds for Core to deal with it, and you are
only told if it is still waiting after that.

- **Desktop:** macOS Notification Center, or `notify-send` on Linux. On by default; Settings ›
  Notifications turns it off.
- **Phone:** through [ntfy](https://ntfy.sh). Install the ntfy app, subscribe to a topic only you
  know (anyone who knows the name can read it, so make it long and random), then add
  `export ORBYTE_NTFY_URL=https://ntfy.sh/<your-topic>` to your shell and restart Orbyte. A
  self-hosted ntfy server works too; `ORBYTE_NTFY_TOKEN` is sent for a protected topic. With the
  phone app paired (below), tapping a push opens that mission.

## Configuration

Open **Settings** at the bottom of the sidebar to change, without touching your shell:

<p align="center">
  <img src="assets/ui-settings.png" alt="Settings page: agents running at once, model per role, review every new PR, start Core with Orbyte, and per-repository defaults" width="80%">
</p>


- **Agents:** how many run at once, the model for every agent or per role, whether every new PR gets a Review agent, and whether Core starts with Orbyte.
- **Repositories:** the base branch PRs are opened against, and whether Core's plans skip QA or review by default.
- **Jira:** site, email, which tickets to import, and the status a ticket moves to when work starts.
- **GitHub and GitLab:** whether each is connected and how, plus a GitHub Enterprise or self-hosted GitLab address.
- **Appearance:** theme, and the translucent window in the Mac app.

The daemon saves these in `~/.orbyte/settings.json` (readable only by you), so the board, the CLI, Core
and the Mac app all use the same values. An environment variable from the table below always wins:
Settings shows such a value as set in your shell instead of letting you edit it. Tokens are never saved
there; they stay in your shell, `gh` or `glab`, and Settings only shows whether each service is connected.
Agent limits, models, automatic review and repository defaults apply at once; Jira and code host
addresses and Start Core apply when Orbyte restarts (Settings has a Restart button).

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
| `ORBYTE_JIRA_AUTO_PLAN` | off | `1`: tickets that newly match the JQL go to Core to plan |
| `ORBYTE_NOTIFY_DESKTOP` | on | `0`: no desktop notifications |
| `ORBYTE_NTFY_URL` | off | ntfy topic URL for phone pushes, e.g. `https://ntfy.sh/<secret-topic>` |
| `ORBYTE_NTFY_TOKEN` | | access token for a protected ntfy topic |
| `ORBYTE_REMOTE_ADDR` | off | phone app address, e.g. `100.64.0.5:7734` (a Tailscale address) |
| `ORBYTE_PHONE_URL` | `http://` + the address | how phones reach it, e.g. the `https://….ts.net` address from Tailscale Serve |
| `ORBYTE_GITLAB_URL` | `https://gitlab.com` | your GitLab instance (self-hosted supported) |
| `ORBYTE_GITLAB_TOKEN` | `GITLAB_TOKEN` | GitLab personal or project access token, scope `api` |
| `ORBYTE_GITHUB_TOKEN` | `GH_TOKEN`, `GITHUB_TOKEN` | GitHub token |
| `ORBYTE_GITHUB_API_URL` | `https://api.github.com` | GitHub Enterprise: `https://ghe.example.com/api/v3` |
| `ORBYTE_MAX_AGENTS` | `6` | how many worker agents may run at once (`0` = no limit); Core does not count |
| `ORBYTE_MODEL` | Claude's default | model for every agent (`opus`, `sonnet`, `haiku`, `fable` or an id), passed as `--model` so your own Claude Code default is untouched |
| `ORBYTE_MODEL_DEV`, `_QA`, `_REVIEW`, `_CORE` | `ORBYTE_MODEL` | model for one role, e.g. `ORBYTE_MODEL_REVIEW=sonnet` |
| `ORBYTE_AUTO_REVIEW` | off | `1`: start a Review agent whenever a Dev agent's PR/MR opens (with sign-off on, you choose when you approve) |
| `ORBYTE_SIGN_OFF` | on | `0`: finished Dev work goes on to QA and Review without your approval |
| `ORBYTE_CORE_LIVE` | off | `1`: type each crew update into Core's chat as it happens, instead of with your next message |

## Roadmap

| Phase | Goal | Status |
| --- | --- | --- |
| 0 · Foundations | Daemon, CLI, worktree per agent, Claude Code in tmux, hooks | Done |
| 1 · Jira to PR | Jira intake, PRs/MRs on GitHub and GitLab, CI failures routed back to the agent, Core planner you approve, SQLite | In progress (all but SQLite done) |
| 2 · Crew + review | Review and QA agents, PR comments and conflicts routed back, desktop UI, native macOS and Linux apps, cost per mission | Done |
| 3 · Phone | Approve plans and merges from your phone, push notifications | Done (phone app over Tailscale, ntfy pushes, desktop notifications) |
| 4 · QA hands | Preview environment per mission, QA agent writes and runs e2e tests, multi-repo missions | Planned |
| 5 · Launch | Installer, docs, demo | Started (release builds for Linux and macOS, CI) |

Details and design rules: [PLAN.md](PLAN.md).

## Develop

```sh
go vet ./... && go test -race ./...
```

The code so far uses only the Go standard library. Tests that need tmux skip when it is missing.

## Acknowledgements

Orbyte's architecture is informed by [agent-orchestrator](https://github.com/AgentWrapper/agent-orchestrator)
(Apache-2.0): durable facts with derived status, observe-then-reduce lifecycle, a thin CLI over a
loopback daemon. Orbyte's code is written from scratch.

## License

[Apache-2.0](LICENSE)
