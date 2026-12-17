# More coding agents

Run Dev, QA and Review on Antigravity, Gemini CLI, OpenCode, GitHub Copilot CLI or Grok Build. Back to the [README](../README.md).

## The agents

| Agent | Command | Install | Needs |
| --- | --- | --- | --- |
| Antigravity CLI | `agy` | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` | A Google account |
| Gemini CLI | `gemini` | `npm install -g @google/gemini-cli` | A Google account or Gemini API key |
| OpenCode | `opencode` | `curl -fsSL https://opencode.ai/install \| bash` | A model provider you sign in to in OpenCode |
| GitHub Copilot CLI | `copilot` | `npm install -g @github/copilot` | A GitHub Copilot plan |
| Grok Build | `grok` | `curl -fsSL https://x.ai/cli/install.sh \| bash` | SuperGrok or X Premium+ |

Google has replaced Gemini CLI with the Antigravity CLI, so pick Antigravity unless you still run Gemini CLI.

Install the one you want, start it once in a terminal and sign in. Then pick it in **Settings › Agents ›
Coding agent** for Dev, QA or Review agents. Or start one directly:

```sh
orbyte spawn --agent opencode --repo ~/code/api "Add rate limiting to /login"
```

Core always runs on Claude Code. One crew can mix agents. For example, Claude Code can be the Dev while
Copilot reviews.

## How Orbyte works with them

Claude Code and Codex tell Orbyte what they are doing through hooks, and their conversations are
files that Orbyte reads. These five CLIs work differently, so Orbyte follows them from their terminal:

- **Starting:** Orbyte starts the CLI in the agent's own worktree, as you would. Once the CLI has drawn
  itself and gone still, Orbyte types the agent's first message: its role (the same as Claude Code
  agents get) and then its task. Gemini CLI gets the message on its command line instead (`-i`).
- **Working and done:** a screen that keeps changing (a spinner, streaming output) is an agent at work.
  A screen that has been still for 8 seconds is an agent whose turn is over. That moves the card, starts
  sign-off and tells Core, as a finished Claude Code turn does.
- **Questions:** a numbered menu on screen, such as trusting the folder or allowing a command, shows as
  *Needs you* and is answered from Orbyte.
- **Chat:** these CLIs keep no conversation that Orbyte can read, so their mission page opens on the
  Terminal tab and has no Chat view. Token counts and plan usage are not shown for them.
- **Model:** each CLI uses the model set in its own settings. Orbyte's model settings are for Claude Code.
- **Restart:** Gemini CLI and OpenCode pick up their last conversation. The others start fresh.

To run a CLI from somewhere else, or with extra flags, set `ORBYTE_<AGENT>_CMD`, for example
`ORBYTE_OPENCODE_CMD="opencode --log-level warn"` or `ORBYTE_COPILOT_CMD=/opt/copilot/bin/copilot`.

## Testing

Orbyte's tests drive each of these with a stand-in CLI that draws a prompt, works for a moment and
answers. Those tests cover how Orbyte starts, types to, follows and stops a terminal agent. They cannot
show how a particular CLI behaves after an update. When you first use one, start a small task and check
these four things:

1. Its first message arrived as one message.
2. The card shows it working while it works.
3. The card moves on within about 10 seconds of it finishing.
4. Its questions show up under *Needs you*.

If an always-moving element on screen keeps the card "working", such as a clock in the CLI's status bar,
that CLI needs a closer look. Please open an issue with a screenshot of its terminal.
