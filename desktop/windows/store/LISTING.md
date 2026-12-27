# Submitting Orbyte to the Microsoft Store

1. Run **Actions › Store package** with the version (a release does it by itself), and download **Orbyte-msix**.
2. In Partner Center open Orbyte, start a submission and upload `Orbyte.msix` under **Packages**.
3. Fill in the rest with the text below, add screenshots (`assets/ui-*.png`), and submit.

Each upload needs a higher version than the one before.

**Category:** Developer tools

**Privacy policy URL:** https://github.com/yashsrivastavv/orbyte#what-leaves-your-machine

**Short description:** A local crew of coding agents that takes a ticket to a tested pull request, with your approval at each step.

**Description**

> Orbyte runs a small crew of coding agents on your own computer. A Dev agent makes the change, QA tests it and Review
> reads it, each in its own Git worktree, and you approve the work before it moves on. Start from a Jira ticket or a
> sentence, answer the agents' questions in one place, and merge the pull request yourself.
>
> You need Git for Windows and Claude Code, installed and signed in; agents use your own account with them. Agents run
> on Windows itself (beta) or inside WSL. Orbyte is free and open source, with no account and no analytics.

**Why it needs runFullTrust**

> Orbyte is a desktop developer tool. It starts command-line programs the user has installed (Git, Claude Code) in
> repositories the user chooses, shows a notification-area icon, and runs a local web server on 127.0.0.1 for its window.

**Why it needs unvirtualizedResources**

> The tools Orbyte starts are the user's own (git, npm, gh, Claude Code). They read and write their normal settings in
> AppData. With write virtualization on, what they save would go to a private copy inside this package, so a sign-in or
> setting made there would be missing everywhere else and lost on uninstall.

**Notes for certification**

> With neither Git nor Claude Code installed, Orbyte asks for them and offers to open their download pages. To see the
> app: install Git for Windows, open Orbyte, choose "On Windows (beta)", then "Open Orbyte anyway" when it asks for
> Claude Code. The board opens in a window; running agents needs a Claude account.
