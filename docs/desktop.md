# The desktop app

The board, each agent's terminal and chat, and the Mac, Linux and Windows apps. Back to the [README](../README.md).

## Desktop UI

```sh
orbyte ui          # opens http://127.0.0.1:7733 in your browser
```

<p align="center">
  <img src="../assets/ui-board.png" alt="Orbyte missions board in dark theme: a Needs you list with a merge, a permission request and a plan review, then columns for Planning, Dev, QA, Review and CI, and Ready to merge" width="100%">
</p>
<p align="center"><sub>Screenshots use stand-in agents and a sample Jira project. <a href="../assets/ui-board-light.png">Light theme</a>.</sub></p>

Everything waiting on you sits in one **Needs you** list at the top: permission requests you can allow or deny
in place, plans to review, and PRs ready to merge. At the bottom of the
sidebar, **Connect phone** shows a QR code to pair your phone, and the gear opens Settings.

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
  <img src="../assets/ui-mission.png" alt="Mission PAY-147: Anvil's live terminal fixing a failing CI run, the pipeline and the hand-offs" width="100%">
</p>

### In the menu bar

Close the window and Orbyte stays in the Mac menu bar, or the tray on Linux and Windows. The number beside the
icon (on Windows, a dot on it) is how many agents need you. Click it for one line about the crew, the agents
waiting on you with what each one asks (click one to open it), **Open Orbyte** and **Quit Orbyte**.

Quitting closes the app; on macOS, Linux and native Windows the agents keep running. For agents in WSL the app is what
keeps WSL awake, so quitting can stop them and it asks first. On Windows the tray also shows a notification when an agent needs you
and has **Start with Windows**. On Linux the icon needs a desktop that shows app indicators (Ubuntu does; plain GNOME needs the
AppIndicator extension) and the `gir1.2-ayatanaappindicator3-0.1` package, which the `.deb` recommends. Without them,
closing the window quits the app as before.

### Terminal and Chat views

Each agent's panel has two views of the same running Claude Code session. **Terminal** is the live
screen, as in Claude Code. **Chat** reads the session's transcript and shows it like the Claude app:
the task, every message (labelled You, Orbyte or the agent that sent it), Claude's replies, and
each tool call as one line you can open for its output. Switching is instant and changes nothing in
the agent; the app remembers which view you use. Pickers such as `/model` and permission menus are
answered with the buttons under either view.

<p align="center">
  <img src="../assets/ui-chat.png" alt="Anvil's mission in the Chat view, light theme: Anvil's replies, an Orbyte message with the failing CI log, and Ran and Edited tool lines" width="100%">
</p>

### Typing to an agent

The prompt under each agent's live terminal works like Claude Code's own: type a message, or a
`/` command such as `/model` or `/compact`. While Claude has a menu open, your arrow keys, Enter,
Esc, Tab, digits and `s` go straight to it. In Claude Code's `/model` picker, Enter also saves the
model as your default for every new Claude Code session; press `s` to change only that agent.

Enter sends, Shift+Enter starts a new line. **Esc** in an empty box interrupts a working agent, as
in Claude Code's terminal, and a **Stop** button shows while it works; with text in the box Esc does
nothing, so a draft is never lost. **↑** on the first line brings back what you sent that agent
before, **↓** goes forward again to what you had typed. Paste or drop a picture to attach it.
Tab and Shift+Tab in an empty box go to the agent (Shift+Tab switches Claude Code's permission mode;
the Mode chip does the same).

From the CLI, `orbyte spawn --model sonnet "..."` picks a model at start (`ORBYTE_MODEL` and
`ORBYTE_MODEL_<ROLE>` set defaults), and `orbyte model Forge haiku` restarts an agent on another
model with its conversation kept. Both use `--model`, so your own default is untouched.

### Open in your editor

The folder button at the top of an agent opens its worktree in the app you used last. The ▾ next to
it lists the rest: Finder or Files, Terminal (iTerm when installed; on Linux GNOME Terminal, Konsole,
kitty, Alacritty and others), VS Code, Cursor, IntelliJ IDEA, Antigravity, Windsurf and Zed, whichever
are installed (Toolbox, snap and Homebrew installs included), and **Copy path**. Each shows the
app's own icon, read from the copy installed on your computer (the app bundle on macOS, its desktop
entry and icon theme on Linux); an app whose icon can't be found keeps a plain one. It only ever opens
that agent's own folder. Core has no code folder, so it has no such button.

### Pictures

Attach a picture to a message with the picture button, or paste or drop a screenshot into the box.
Click a sent picture to see it full size over the app; Esc, ✕ or a click beside it closes it. In
**Plan with Core**, **Add picture** (or paste / drop into the notes) gives the planner mock-ups and
screenshots: they are copied into its folder and named in its task.

### Status bar and plan usage

A bar runs along the bottom of the window.

On the left, each agent has its plan usage: a meter for the 5-hour window, then each window's use and the time left until it resets, such as `42% 2h 48m · 59% 4d 6h` (5-hour, then weekly). The meter turns amber at 75% and red at 90%. Hover over it for the exact reset times. The refresh button checks again.

Claude Code reports these numbers to its status line on Pro and Max plans, with each reply an agent gets. Orbyte gives its agents a status line command (`orbyte statusline`) that saves them, then runs your own status line, if you have one, as before. Codex writes them into its session files, which Orbyte reads. No account tokens are read. Because the numbers arrive with a reply, they stand still while every agent is idle. A reading older than 10 minutes is dimmed and says how old it is. With an API key or a company gateway there is no plan limit, so no meter shows.

On the right are:
- how many agents are running, and how many of them are working right now;
- their worktrees;
- the memory used by the agents and everything they started, such as builds, test runs and servers;
- the connected hosts (GitHub, GitLab, Jira), shown amber when one needs attention;
- the daemon's version, with a green dot while it is running.

### Updates

When a new version is out, a bar at the bottom of the sidebar says **Update available**. Click it to
download; the ring fills as it arrives. Orbyte then shows what is new and asks to restart:
**Restart & install** installs it and reloads the window into the new version, **Later** keeps it
ready in the bar. Settings › Updates does the same and shows each step.

When a newer Claude Code or Codex is out, a card in the sidebar shows the agent and both versions;
**Update** runs `claude update`, or for Codex `brew upgrade` / `npm install -g`, matching how it was
installed. Settings › Updates has a row per agent with **Check now**. Running agents keep their
version until you restart them; new agents start with the new one. The newest versions are read from
npm (`ORBYTE_CLAUDE_LATEST_URL` and `ORBYTE_CODEX_LATEST_URL` point them at a company mirror). The
Claude Code card shows the Claude mark; Codex shows a plain badge until OpenAI's icon is added as
`internal/ui/static/agents/codex.svg`.

### Themes

**Settings › Appearance › Theme** shows a small preview of each theme: Orbyte Dark and Light, Graphite,
Midnight, Nord, Dracula, Catppuccin Mocha and Latte, Solarized Dark and Light, and Paper. Your choice is
remembered on this computer. Until you pick one, Orbyte follows your
system's light or dark setting.

### Claude Code commands

Type `/` in an agent's message box to list Claude Code's commands. ↑ ↓ move, Enter runs one, Tab
fills it in. A command that opens a menu, such as `/model` or `/resume`, shows that menu in place
of the message box, as Claude Code does: ↑ ↓ and Enter, a number, or a click picks; Esc closes it.

### Animations

Small animations show what changed. Cards glide to their new column, and pages fade in as they open. Steps fill in as they finish, counts pop when they change, and a pull request that gets merged earns a short burst of confetti. Switching between light and dark reveals the new theme in a circle from where you clicked.

To turn them off, go to **Settings › Appearance › Animations**. They are also off when your system asks for reduced motion.

### Permission requests

Claude Code's permission dialog appears as buttons: **Allow once**, **Allow always**, **Deny**, and
any other option Claude Code offers under its own words. **Allow always** is remembered for the whole
repository: every new agent there gets it, so it doesn't ask again. Settings › Agents › Allowed
without asking lists those rules (remove one and agents ask again). Every agent may also run
Orbyte's own read and message commands (`orbyte ls`, `send`, `history`, `peek`, `plan show`, …)
without asking; starting, stopping or deleting agents, pushing and posting still ask. Rules your
organisation sets in Claude Code's managed settings always win.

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

### Windows app

Get it from the [Microsoft Store](https://apps.microsoft.com/detail/9NZPL45KZB77) or run Orbyte-Setup.exe; see
[Install](install.md#windows). The board has a window of its own that remembers its size and place, and links open in
your browser. Closing the window leaves Orbyte next to the clock. If Orbyte's daemon stops answering, the window says so
and reconnects by itself.

**Restart** in Settings restarts the daemon in place on every platform: same binary and environment,
settings read again, agents untouched.

The board updates live. Columns follow the work: Planning, Dev, QA, Review & CI, Ready to merge, Done.
Click a card to see the agent's live terminal, message it, rename it, open its PR or MR, start a
review, or stop it. The UI is served by the daemon on loopback only and refuses requests from other
websites.
