# Core and planning

Core, the agent you talk to, and how it plans tickets into Dev, QA and Review tasks. Back to the [README](../README.md).

## Talking to Core

<p align="center">
  <img src="../assets/ui-core.png" alt="Core's page in the Chat view: the user asks Core to plan PAY-151, Core checks the crew with orbyte ls, starts the plan, and reports the plan, a permission request and a PR ready to merge" width="100%">
</p>

```sh
orbyte core start                                       # or: Talk to Core in the app
orbyte core "Plan PAY-151 in ~/code/payments-api, skip QA, start when the plan has one dev task"
orbyte core "What is Anvil stuck on?"
orbyte peek Core                                        # Core's latest replies
```

Core is a Claude Code agent that never writes code. It runs the crew with the same `orbyte`
commands you have.

**Core follows its crew.** You don't have to ask Core how the workers are doing. Every change
(a worker needs input, fails CI, gets review comments or conflicts, finishes a turn, has a green
PR, merges or exits, a plan is proposed or done) is typed into Core's chat on its own. Routine
changes are gathered for about 20 seconds and arrive as one batch. A worker that is blocked on a
question goes through at once. Nothing is typed while you have unsent text in Core's box. Core
unblocks what it can, tells you in a line or two what needs your decision, and stays quiet about
routine progress.
Meanwhile Orbyte handles the routine reactions itself, as Agent Orchestrator does: CI failures and
review comments go straight to the Dev agent, and once the Dev pushes fixes and finishes its turn
(and you sign off on them), the PR goes back to its Review agent for another look. Anything that
needs you reaches you as an alert and in Needs you.

A question or permission request from any agent also shows in Core's chat, above the message box, with what it is about
and its options as buttons. Tick boxes and an answer in your own words work there too; you do not need a terminal.
To save tokens, turn off Settings › Agents › Core follows the crew (`ORBYTE_CORE_LIVE=0`): changes
then go to Core along with your next message, shown as one collapsed line above your words. Core does not count
toward `ORBYTE_MAX_AGENTS`; `ORBYTE_CORE=1` starts it with the daemon.

**Agents carry on by themselves.** When a usage limit stops an agent in the middle of its task, it
shows as paused until the limit resets, and then goes on. Claude Code mostly does this itself; Orbyte
steps in for weekly limits, for Codex, when Claude Code's own setting is off, and when it did not go
on. Errors of the service are tried again after one, three, ten and thirty minutes. An agent that
stops again and again is left for you. After a restart of the computer (or of Orbyte with its
agents), those cut off in the middle of a step are opened again with their conversation and told to
carry on; those that were done stay closed until you write to them. An agent you stopped, or quit in
its own terminal, is never started again. Each paused agent has **Carry on now** and **Don't carry on
by itself**; Settings › Workflow › Carry on by themselves (`ORBYTE_AUTO_RESUME=0`) turns it off for all.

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
    <td width="50%"><img src="../assets/ui-repo.png" alt="Plan with Core dialog: Jira ticket PAY-151, the repository picker preselecting payments-api because the ticket links to github.com/acme/payments-api"></td>
    <td width="50%"><img src="../assets/ui-plan.png" alt="Core's plan for PAY-151: a Dev task, a QA task and a Review task, with buttons to send feedback, skip QA or review, cancel, or approve and start"></td>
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
the CLI; `--force` (or "Use this repository anyway") overrides it.

**A repository you don't have yet.** Choose **Clone a repository…** in the picker and paste its
address (`https://github.com/acme/api`, `git@gitlab.example.com:team/api.git` or just
`github.com/acme/api`), or press **Clone it** when a ticket links a repository that isn't on this
computer. Orbyte clones it once into `~/.orbyte/repos/<host>/<owner>/<name>` with your own git login
(it never asks for a password: sign in once in a terminal, or use the SSH address), and every agent
then gets its own worktree from that clone. If you already have a checkout of that repository,
Orbyte uses it instead. From the CLI: `orbyte repos clone <address>`. Core always passes `--repo`,
and a path inside an agent's worktree resolves to the main checkout it belongs to.
