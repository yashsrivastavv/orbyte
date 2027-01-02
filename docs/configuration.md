# Configuration

Settings in the app, and every environment variable. Back to the [README](../README.md).

## Configuration

Open **Settings** at the bottom of the sidebar to change, without touching your shell:

<p align="center">
  <img src="../assets/ui-settings.png" alt="Settings page: agents running at once, model per role, review every new PR, start Core with Orbyte, and per-repository defaults" width="80%">
</p>


- **Agents:** how many run at once, the permission mode, the model and coding agent per role, the commands agents may run without asking, whether every new PR gets a Review agent, and whether Core starts with Orbyte.
- **Repositories:** the base branch PRs are opened against, and whether Core's plans skip QA or review by default.
- **Jira:** site, email, which tickets to import, and the status a ticket moves to when work starts.
- **GitHub and GitLab:** whether each is connected and how, plus a GitHub Enterprise or self-hosted GitLab address.
- **Appearance:** theme, animations and density (comfortable or compact).

The daemon saves these in `~/.orbyte/settings.json` (readable only by you), so the board, the CLI, Core
and the Mac app all use the same values. An environment variable from the table below always wins:
Settings shows such a value as set in your shell instead of letting you edit it. Tokens are the
exception: they are never saved there. One you add in Settings goes to your system keychain and wins over your shell's
(see [Pull requests](pull-requests.md#pull-requests-merge-requests-and-ci)).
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
| `ORBYTE_JIRA_TOKEN` | | Atlassian API token (or save it in Settings › Jira, which wins) |
| `ORBYTE_JIRA_JQL` | `labels = orbyte AND statusCategory != Done ...` | which tickets `jira ls` shows |
| `ORBYTE_JIRA_START_STATUS` | off | e.g. `In Progress`: move the ticket and comment when a Dev agent starts |
| `ORBYTE_JIRA_AUTO_PLAN` | off | `1`: tickets that newly match the JQL go to Core to plan |
| `ORBYTE_NOTIFY_DESKTOP` | on | `0`: no desktop notifications |
| `ORBYTE_NTFY_URL` | off | ntfy topic URL for phone pushes, e.g. `https://ntfy.sh/<secret-topic>` |
| `ORBYTE_NTFY_TOKEN` | | access token for a protected ntfy topic |
| `ORBYTE_REMOTE_ADDR` | off | phone app address, e.g. `100.64.0.5:7734` (a Tailscale address) |
| `ORBYTE_PHONE_URL` | `http://` + the address | how phones reach it, e.g. the `https://….ts.net` address from Tailscale Serve |
| `ORBYTE_GITLAB_URL` | `https://gitlab.com` | your GitLab instance (self-hosted supported) |
| `ORBYTE_GITLAB_TOKEN` | `GITLAB_TOKEN` | GitLab personal or project access token, scope `api` (or save it in Settings, which wins) |
| `ORBYTE_GITHUB_TOKEN` | `GH_TOKEN`, `GITHUB_TOKEN` | GitHub token (or save it in Settings, which wins) |
| `ORBYTE_GITHUB_API_URL` | `https://api.github.com` | GitHub Enterprise: `https://ghe.example.com/api/v3` |
| `ORBYTE_MAX_AGENTS` | `6` | how many worker agents may run at once (`0` = no limit); Core does not count |
| `ORBYTE_MODEL` | Claude's default | model for every agent (`opus`, `sonnet`, `haiku`, `fable` or an id), passed as `--model` so your own Claude Code default is untouched |
| `ORBYTE_MODEL_DEV`, `_QA`, `_REVIEW`, `_CORE` | `ORBYTE_MODEL` | model for one role, e.g. `ORBYTE_MODEL_REVIEW=sonnet` |
| `ORBYTE_AUTO_REVIEW` | off | `1`: start a Review agent whenever a Dev agent's PR/MR opens (with sign-off on, you choose when you approve) |
| `ORBYTE_SIGN_OFF` | on | `0`: finished Dev work goes on to QA and Review without your approval |
| `ORBYTE_WINDOWS_MODE` | your choice | Windows app: `native` or `wsl`, where agents run |
| `ORBYTE_WRAP_UP` | on | `0`: agents keep running after their PR merges (no automatic wrap-up) |
| `ORBYTE_AUTO_RESUME` | on | `0`: agents stopped by a usage limit or a restart wait for you instead of carrying on |
| `ORBYTE_PERMISSION_MODE` | Claude's default | permission mode for Dev, QA and Review (`default`, `acceptEdits`, `plan`, `auto`) |
| `ORBYTE_UPDATE_CHECK` | on | `0`: never look for new releases |
| `ORBYTE_CLAUDE_LATEST_URL` | npm | Where the newest Claude Code version is read (a JSON `{"version": …}`), for a company mirror |
| `ORBYTE_CODEX_LATEST_URL` | npm | The same for Codex |
| `ORBYTE_DEVTOOLS` | off | `1`: web inspector in the Linux window, for debugging |
| `ORBYTE_CORE_LIVE` | on | Core follows the crew: updates are typed into Core's chat as they happen (batched; blocked workers at once). `0`: send them with your next message instead |
| `ORBYTE_RESOLVE_THREADS` | on | `0`: leave review threads open after the agent has answered them |
