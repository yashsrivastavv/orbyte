# Security

Orbyte runs coding agents on your machine with access to your repositories and your code host, so
security reports matter a lot.

## Report a problem

Please **don't open a public issue**. Use GitHub's private reporting: the repository's **Security**
tab › **Report a vulnerability**. Include what you found, how to reproduce it, and what an attacker
could do with it.

You'll get a reply within a few days. Once it is fixed and released, you'll be credited in the
release notes unless you'd rather not be.

## Supported versions

Fixes go into the latest release. Orbyte updates itself from inside the app, so please make sure
you're on the latest version before reporting.

## What Orbyte is designed to guarantee

- The daemon listens on loopback only and refuses requests from other websites (Origin and Host
  checks, JSON-only writes).
- The phone listener is off by default, never binds to `0.0.0.0`, and accepts only devices paired
  with a one-time code.
- Tokens are never written to Orbyte's settings or logs.
- Updates are checked against the release's `SHA256SUMS` before they are installed.
- A worktree with uncommitted changes is never deleted.

A way around any of these is a security problem; please report it as above.
