# Codex agents

Run Dev, QA and Review on OpenAI's Codex CLI. Back to the [README](../README.md).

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
