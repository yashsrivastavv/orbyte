# Jira

Connect Jira, import and plan tickets, and keep tickets and agents in step. Back to the [README](../README.md).

## Jira

In **Settings › Jira**, fill in your site and email, save, then choose **Add token** and paste an
[Atlassian API token](https://id.atlassian.com/manage-profile/security/api-tokens). Orbyte signs in
with it before saving it in your system keychain (see
[Pull requests](pull-requests.md#pull-requests-merge-requests-and-ci)), then restarts to connect.

Or set them in your shell before starting the daemon:

```sh
export ORBYTE_JIRA_URL=https://your-site.atlassian.net
export ORBYTE_JIRA_EMAIL=you@example.com
export ORBYTE_JIRA_TOKEN=...            # stays in the daemon, never logged
orbyte start
```

Label tickets `orbyte` in Jira, or use any JQL in Settings. In the app, **Import from Jira** lists them
and searches by key or words; each can be planned with Core or started directly.

<p align="center">
  <img src="../assets/ui-jira.png" alt="Import from Jira dialog: a search box, the JQL in use, and four PAY tickets with Plan with Core and Start agent buttons" width="80%">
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
| Jira gets | One short Orbyte comment per ticket, edited as the work moves on instead of a new comment for each step: the status (In progress, In review, Merged), a link to the PR/MR, the size of the change (commits, files, lines, measured against the branch the PR merges into and kept current as the agent pushes), the agent, and the first few sentences of the agent's summary with when it was written. The plan and the full history stay in Orbyte. If someone deletes the comment, the next step posts a new one |
| Jira moves | To the status you set for each step: **When a Dev starts** (`ORBYTE_JIRA_START_STATUS`), **When a PR opens** (`ORBYTE_JIRA_REVIEW_STATUS`), **When merged** (`ORBYTE_JIRA_DONE_STATUS`). Empty leaves the status alone |
| The agent gets | Every comment a person adds to its ticket, and the new description when the ticket is edited, typed in as a message from "Jira" as soon as it is not waiting on you |
| You get | A notification when someone moves a ticket to a done status while an agent is still on it |

Orbyte's own comments start with "Orbyte", so they are never sent back to the agent. Turning sync on
or restarting Orbyte never replays old comments, and these settings take effect without a restart.
