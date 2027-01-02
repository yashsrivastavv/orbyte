<p align="center">
  <img src="assets/logo.svg" alt="Orbyte logo" width="112" height="112">
</p>

<h1 align="center">Orbyte</h1>

<p align="center"><b>Hand off the ticket. Merge the tested PR.</b></p>

<p align="center">
  A local crew of Claude Code and Codex agents (Dev, QA, Review) that takes a Jira ticket<br>
  to a tested GitHub or GitLab pull request, each agent in its own git worktree.<br>
  You approve every step, from your laptop or your phone.
</p>

<p align="center">
  <a href="https://getorbyte.dev"><b>getorbyte.dev</b></a> ·
  <a href="#install"><b>Install</b></a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#documentation">Docs</a> ·
  <a href="CONTRIBUTING.md">Contribute</a>
</p>

<p align="center">
  <a href="https://github.com/yashsrivastavv/orbyte/releases/latest"><img alt="latest release" src="https://img.shields.io/github/v/release/yashsrivastavv/orbyte?color=C9A2FF"></a>
  <a href="https://apps.microsoft.com/detail/9NZPL45KZB77"><img alt="Get it from the Microsoft Store" src="https://img.shields.io/badge/Microsoft%20Store-Get%20Orbyte-0078D4"></a>
  <a href="LICENSE"><img alt="license" src="https://img.shields.io/badge/license-Apache--2.0-8B7CFF"></a>
  <img alt="platforms" src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-3DDC97">
  <img alt="agents" src="https://img.shields.io/badge/agents-Claude%20Code%20%7C%20Codex-FFB547">
  <img alt="code hosts" src="https://img.shields.io/badge/code%20host-GitHub%20%7C%20GitLab-8A93A6">
  <a href="https://github.com/yashsrivastavv/orbyte/stargazers"><img alt="GitHub stars" src="https://img.shields.io/github/stars/yashsrivastavv/orbyte?style=social"></a>
</p>

<p align="center">
  <img src="assets/ui-board.png" alt="Orbyte missions board in the dark theme: Core in the sidebar, a Needs you list with a PR to merge, a plan to review and a permission request, then Jira missions in Planning, Dev, QA, Review and CI, Ready to merge and Done" width="100%">
</p>

## What it does

Running one coding agent is easy. Running five on real tickets means juggling terminals, missing
permission prompts, copying CI logs around and losing track of who is doing what. Orbyte runs that
part for you:

```mermaid
flowchart LR
  T[Jira ticket<br/>or a sentence] --> P[Core plans it<br/>you approve]
  P --> D[Dev agent<br/>own worktree]
  D --> S{Your sign-off}
  S -->|changes| D
  S --> Q[QA agent]
  S --> R[Review agent]
  Q --> PR[Pull request<br/>GitHub or GitLab]
  R --> PR
  PR -->|CI fails or a review comment| D
  PR --> M[You merge]
```

- **Core**, the agent you talk to, plans a ticket into Dev, QA and Review tasks. Nothing starts
  until you approve the plan.
- **Every agent has a name and its own git worktree and branch** (Forge and Anvil write code,
  Sentry tests, Lens reviews), so the board says "In Sentry's hands", not "worker 3".
- **You sign off** on each Dev agent's work before QA or Review sees it: read its summary and the
  diff, comment on lines, and send it back or approve it.
- **Agents carry on by themselves** after a usage limit resets, or after a restart cut them off.
- **Failures go back to whoever wrote the code**: a red CI run with its log, a review comment, a QA
  finding or a merge conflict. The agent fixes it, pushes, and answers in the PR thread.
- **One "Needs you" list**, on the desktop and on your phone: permission requests, plans, sign-offs
  and PRs ready to merge.

Orbyte never merges for you, never deletes a worktree with uncommitted changes, and never types into
an agent that is waiting for you.

<p align="center">
  <img src="assets/ui-mission.png" alt="Mission PAY-147 in the dark theme: Anvil's live Claude Code terminal fixing a failing CI run, the pipeline from Plan to Merge with CI failing and sent back, and the hand-offs between Anvil, Lens and Orbyte" width="100%">
</p>
<p align="center"><sub>A mission: the pipeline, every hand-off between agents, and the live terminal of whoever holds it. Here Orbyte sent Anvil the failing CI log.</sub></p>

## What works today

| Area | Status |
| --- | --- |
| Coding agents | Claude Code; [Codex CLI](docs/codex.md), and [Antigravity, Gemini CLI, OpenCode, Copilot CLI and Grok Build](docs/more-agents.md) for Dev, QA and Review. Core runs on Claude Code |
| Code hosts | GitHub and GitHub Enterprise; GitLab.com and self-hosted GitLab |
| Tickets | Jira Cloud: import, plan, two-way sync with one Orbyte card per ticket |
| Pipeline | Core plans → you approve → Dev → your sign-off → QA and Review → PR → you merge |
| Feedback loop | CI failures, review comments and merge conflicts routed back to the Dev agent |
| After the merge | The Dev agent and its QA and Review are stopped (turn it off in Settings) |
| Existing PRs | Link a PR or MR in the task and the agent continues it instead of opening a new one |
| Permissions | Answer Claude Code's prompts from the board or phone; "Allow always" carries to every new agent on the repo |
| Apps | macOS app, Linux app (.deb), Windows app ([Microsoft Store](https://apps.microsoft.com/detail/9NZPL45KZB77); agents in WSL, or natively in beta), browser board, iPhone and Android apps |
| Phone access | On your Wi-Fi or [Tailscale](https://tailscale.com) network; no hosted relay yet |
| Not yet | Cursor agents, cloud agents, scheduled tasks |

## Install

You need git, tmux (not on native Windows), and [Claude Code](https://docs.claude.com/en/docs/claude-code)
signed in (`claude` on your PATH). For pull requests, `gh` or `glab`.

**macOS or Linux, one line:**

```sh
curl -fsSL https://github.com/yashsrivastavv/orbyte/releases/latest/download/install.sh | sh
```

It downloads the latest release, checks it against the release's `SHA256SUMS` and installs it: the
app in Applications on a Mac, the `.deb` on Debian and Ubuntu, or the binary in `~/.local/bin`.
Or download [Orbyte.dmg](https://github.com/yashsrivastavv/orbyte/releases/latest/download/Orbyte.dmg),
[orbyte_amd64.deb](https://github.com/yashsrivastavv/orbyte/releases/latest/download/orbyte_amd64.deb)
or [orbyte_arm64.deb](https://github.com/yashsrivastavv/orbyte/releases/latest/download/orbyte_arm64.deb)
yourself.

**Windows 10 or 11:** [get Orbyte from the Microsoft Store](https://apps.microsoft.com/detail/9NZPL45KZB77). Your agents run
in WSL, or on Windows itself (beta), which needs [Git for Windows](https://git-scm.com/downloads/win).
There is also [Orbyte-Setup.exe](https://github.com/yashsrivastavv/orbyte/releases/latest/download/Orbyte-Setup.exe),
which is not code-signed yet, so Windows warns before running it.

Orbyte updates itself from inside the app; the Store updates its own copy. Details, building from source and the macOS
first-open warning: [docs/install.md](docs/install.md).

## Quick start

```sh
orbyte setup                 # once: checks your tools and signs in to Claude Code
orbyte app                   # opens the board (starts Orbyte if it isn't running)
```

On the board, **Plan with Core** takes a Jira ticket or a sentence and a repository (one on your
computer, or paste its GitHub or GitLab address and Orbyte clones it), and shows you the plan before
anything runs. Or from a terminal inside any git repository:

```sh
orbyte spawn "Fix currency rounding on multi-leg refunds"   # a Dev agent, Forge
orbyte ls                                                   # who is doing what
orbyte send Forge "also handle the 5-leg case"
orbyte qa Forge                                             # a QA agent tests Forge's branch
orbyte pr open Forge                                        # push and open the PR or MR
```

Connect Jira and your code host next: [docs/jira.md](docs/jira.md) and
[docs/pull-requests.md](docs/pull-requests.md).

## What leaves your machine

Orbyte runs on your computer. It has no account, no server of its own and no analytics.

- **The daemon listens on 127.0.0.1 only** and refuses requests from other websites. The phone
  listener is off until you turn it on, then binds only to the address you pick (never `0.0.0.0`)
  and accepts only paired devices.
- **Orbyte talks to** your code host's API and `origin` (GitHub or GitLab), Jira if you connect it,
  GitHub Releases to check for updates (turn off with `ORBYTE_UPDATE_CHECK=0`), npm's registry for
  the newest Claude Code and Codex versions, and an [ntfy](https://ntfy.sh) topic if you set one up
  for phone notifications. Nothing else.
- **Tokens** can stay in your shell, `gh` or `glab`. One you paste in Settings goes to your system keychain (Credential Manager on Windows); only
  when the computer has none (common in WSL) is it kept unencrypted in `~/.orbyte/secrets.json`, which only your user can read.
  Tokens are never in `settings.json` or the logs.
- **Updates are verified** against the release's `SHA256SUMS` before they replace anything.
- **The agents themselves** send your code and prompts to their own provider (Anthropic for Claude Code,
  OpenAI for Codex, and so on) under your own account and your organisation's settings, as they do without Orbyte.

To report a security problem, see [SECURITY.md](SECURITY.md).

## Documentation

| Guide | What's in it |
| --- | --- |
| [Install and update](docs/install.md) | Every install option, building from source, updates |
| [The desktop app](docs/desktop.md) | The board, terminal and chat views, typing to agents, permissions, opening an agent in your editor |
| [Core and planning](docs/core.md) | Talking to Core, plans, how the right repository is chosen |
| [Pull requests, reviews and CI](docs/pull-requests.md) | Opening PRs and MRs, continuing an existing one, CI and review feedback |
| [Jira](docs/jira.md) | Connecting, importing, automatic planning, two-way sync |
| [Phone and notifications](docs/phone.md) | Pairing the iPhone and Android apps, desktop and ntfy notifications |
| [Codex agents](docs/codex.md) | Running Dev, QA and Review on Codex |
| [More coding agents](docs/more-agents.md) | Antigravity, Gemini CLI, OpenCode, Copilot CLI and Grok Build |
| [Configuration](docs/configuration.md) | Settings and every environment variable |
| [Architecture](docs/architecture.md) | How Orbyte is built, for contributors |
| [Development](docs/development.md) | Build, test and run a second Orbyte safely |

## Roadmap

| Next | Why |
| --- | --- |
| Reach your crew away from home without Tailscale | The phone app should work anywhere |
| Linux AppImage; native Windows out of beta | More machines |
| Scheduled and webhook-started tasks | "Every night, fix flaky tests" |

The full plan and design rules: [PLAN.md](PLAN.md). Ideas and bugs: [open an issue](https://github.com/yashsrivastavv/orbyte/issues/new/choose).

## Contributing

Bug reports, ideas and pull requests are welcome. Start with [CONTRIBUTING.md](CONTRIBUTING.md);
issues labelled [good first issue](https://github.com/yashsrivastavv/orbyte/labels/good%20first%20issue)
are small and well described. Please follow the [code of conduct](CODE_OF_CONDUCT.md).

## Acknowledgements

Orbyte's architecture is informed by [agent-orchestrator](https://github.com/AgentWrapper/agent-orchestrator)
(Apache-2.0): durable facts with derived status, observe-then-reduce lifecycle, a thin CLI over a
loopback daemon. Orbyte's code is written from scratch.

## License

[Apache-2.0](LICENSE)
