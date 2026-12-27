# Contributing to Orbyte

Thanks for helping. Bug reports, ideas, docs fixes and code are all welcome.

## Report a bug or suggest something

[Open an issue](https://github.com/yashsrivastavv/orbyte/issues/new/choose) using the template. The
most useful bug reports include your platform, `orbyte version`, what you did, what you expected, and
the last lines of `~/.orbyte/daemon.log` (check it for anything private first). A screenshot of the
board helps a lot.

Security problems: please don't open a public issue. See [SECURITY.md](SECURITY.md).

## Find something to work on

- Issues labelled [good first issue](https://github.com/yashsrivastavv/orbyte/labels/good%20first%20issue)
  are small and come with the files involved and what "done" means.
- [help wanted](https://github.com/yashsrivastavv/orbyte/labels/help%20wanted) are bigger pieces
  where help is welcome.
- For anything larger than a small fix, comment on the issue (or open one) first, so we agree on the
  approach before you spend time on it.

## Set up

Go 1.24+, git and tmux. Then:

```sh
git clone https://github.com/yashsrivastavv/orbyte.git && cd orbyte
go build -o bin/orbyte ./cmd/orbyte
go vet ./... && go test -race ./...
```

To try your build without touching your own Orbyte, run it with its own data folder, port and tmux
socket; see [docs/development.md](docs/development.md). [docs/architecture.md](docs/architecture.md)
explains how the pieces fit.

## Make a change

1. Fork, and branch from `main`.
2. Keep the change focused: one fix or feature per pull request.
3. Add or update a test. A bug fix comes with a test that fails without it.
4. Run `gofmt -l .` (prints nothing), `go vet ./...` and `go test -race ./...`.
5. UI changes: try them in the light and dark themes, and check the browser console for errors.
   Add a screenshot to the pull request.
6. Update the docs if behaviour changes. Write for someone using Orbyte, in plain words.
7. Open the pull request using the template.

## How the code is written

- The Go code uses only the standard library. Please ask before adding a dependency.
- Facts are stored, status is derived when read. Only `internal/lifecycle` writes activity.
- Never delete a worktree with uncommitted changes, and never type into an agent that is waiting for
  the user.
- Never put a token in settings, logs or a command line. Tokens come from the environment, `gh`, `glab`, or
  `internal/secrets` (the system keychain, else a file only the user can read).
- Messages people read (errors, the board, notifications) say what happened and what to do, in
  plain words.

## Commits

Short, imperative first line ("Keep permission buttons distinct"), then a few lines on why when it
isn't obvious. Mention the issue it fixes ("Fixes #12").

By contributing you agree that your contribution is licensed under the [Apache-2.0](LICENSE) license.
