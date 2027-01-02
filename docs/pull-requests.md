# Pull requests, reviews and CI

How agents open PRs and MRs, and how CI failures and review comments get back to them. Back to the [README](../README.md).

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
change, pushes and replies inside the thread. Once the agent's reply is the last word in a thread,
Orbyte resolves it on GitHub and GitLab, so the PR shows only what is still open. If the reviewer
writes again in the thread before that, it stays open and the new reply goes to the agent
(`ORBYTE_RESOLVE_THREADS=0` leaves every thread for you to resolve). A resolved thread is done. Agents post with your account, so replies by the PR's author
inside a thread are taken as the agent's and are not forwarded (your own follow-up replies in a
thread included; start a new comment for new feedback). Agents need `gh` and, for GitLab, `glab`
installed and logged in (`glab auth login --hostname gitlab.yourco.com` for self-hosted GitLab).
If the PR or MR has merge conflicts, the agent is asked to rebase.

## Reviewing changes

**Review changes** on a finished Dev opens its summary and the whole diff: committed or not, new
files included, and without what a merge brought onto the branch. Click a line's number to comment
on it; Shift-click another line for a range. **Ask for changes** sends your note and every comment,
each with its file, line and code, to the Dev. Comments you have not sent are kept on this computer,
and follow their line if the Dev changes the file meanwhile.

When the Dev is done again, the review shows what you asked for, and **Since you asked** shows only
what changed after it. A file you ticked as viewed comes back if it changes. **Changes** on a Dev's
page shows the same diff while it is still working, and lets you comment then too.

## When a pull request merges

Two minutes after a Dev's PR or MR merges, once the Dev is quiet, Orbyte wraps it up: it stops the
Dev and its QA and Review agents and removes their worktrees when nothing in them is uncommitted.
The branches stay, and the card stays in Done with a line saying what was stopped. A Dev that you or
Core gave more to do after the merge (a revert, a follow-up) keeps running and is not wrapped up.
Turn this off in **Settings › Workflow › Wrap up agents when their PR merges** (or
`ORBYTE_WRAP_UP=0`).

## QA's tests

A QA agent starts from the Dev's branch, writes tests for the change, and runs the whole test suite. It never fixes product code. It commits its tests on its own branch, in commits that contain tests only, and sends its results to the Dev.

When it does, Orbyte adds those commits to the message, with the `git cherry-pick` command that puts them on the Dev's branch. Every worktree shares one repository, so the commits are already there to pick. The Dev adds them, fixes the product code if a test fails, and pushes. The tests then ship in the same pull request as the change. Commits that the Dev's branch already has are never asked for again.

Orbyte only finds a PR for a Dev on its own branch, on another origin branch that points at its latest commit, or (on GitHub and GitLab) through any PR that contains that commit. So a PR that someone else opened for the Dev's work is picked up too, and so is a new PR, such as a revert, after its last one was merged.

## Which branch the work merges into

Every agent knows the branch its work merges into: the target of its PR or MR once it has one;
before that, `--target <branch>` on `orbyte spawn` (or a plan's target), the repository's base branch
in Settings, or the default branch. New agents start from it, PRs open against it, and every
comparison (the sign-off, the Jira card, the diff QA and Review are told to read) measures the work
against where the branch left it. A team that merges into `release` while `master` lags behind sees
only the agent's own commits, not everything `release` has that `master` doesn't.

## Changes to a PR that is already open

Ask for changes and include the PR or MR link (in a message to Core, `orbyte spawn`, or the ticket
you plan), and the Dev agent continues that PR instead of starting a new one: it starts on the PR's
branch with its earlier commits, pushes back to the same branch, and the PR updates. A second Dev
agent on the same PR is refused (message the first one instead). A merged or closed PR, or one from
a fork, is not continued: the agent is told why and works on a new branch.

New agents otherwise start from the repository's base branch as `origin` has it (fetched first), not
from whatever branch your checkout is on, so your own unpushed commits never end up in an agent's PR.

## Pull requests, merge requests and CI

Give Orbyte a token for your code host in **Settings › Connections**. **Get token** opens the page
where that host's tokens are made and managed; then choose **Add token**, paste it and choose
**Check and save**:

- GitLab: a personal access token with the `api` scope. For self-hosted GitLab, set its address
  first. The form links to the page that creates the token.
- GitHub: a classic token with the `repo` scope (`read:org` for organisation repositories), or a
  fine-grained one with Contents and Pull requests (read/write) and Checks and Actions (read). A
  `gh auth login` is picked up without any token.

Orbyte signs in with the token before saving it, so a wrong or expired one is caught straight
away. It keeps the token in your system keychain: macOS Keychain, Windows Credential Manager, or your login keyring on Linux
(through `secret-tool`, which the Linux package installs as `libsecret-tools`). Only when there
is no keyring does it go into `~/.orbyte/secrets.json`,
which only you can read. Tokens are never written to Orbyte's settings and never shown again;
**Change token** replaces one and **Remove** deletes it. Orbyte restarts to use the new token, and
your agents keep running.

You can still set them in your shell instead (`~/.zshrc` on macOS, `~/.bashrc` on Linux). A token
saved in Settings wins over one from the shell:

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

**Pushes refused with 403.** A Claude Code bug can make its plugin-marketplace update point your
repository's `origin` at a marketplace repository, and every worktree shares that setting, so pushes
go there and are refused. Orbyte checks `origin` before and after each agent starts, every 15
seconds and before each push; when it points at one of your Claude Code marketplaces, Orbyte puts
the last correct URL back and says so on the agent. It never changes `origin` to anything else.

A repo with no pipeline at all is ready to merge once you have signed off on the Dev's work and
nothing was pushed after your approval; with sign-off off, an open PR without CI stays "in review"
until you merge it yourself. The PR/MR description carries the full task the agent was given.

**Pull requests** in the desktop sidebar lists every PR and MR the crew opened, grouped as Ready to
merge, Needs fixing (failing CI or conflicts), In review, Merged and Closed, with a project filter
and a button to open it on GitHub or GitLab. The number beside it counts what is ready to merge.
The phone app has the same list in its PRs tab.

<p align="center"><img src="../assets/ui-prs.png" alt="Pull requests page grouped by Ready to merge, Needs fixing and In review" width="900"></p>
