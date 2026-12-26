# Install and update

Every way to install Orbyte, building from source, and how updates work. Back to the [README](../README.md).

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
Settings › Updates, or `ORBYTE_UPDATE_CHECK=0`). When one is out, the sidebar shows **Update available**;
click it to download it, then **Restart & install**. Orbyte checks it against the release's `SHA256SUMS`, puts it in place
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
