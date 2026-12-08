# Development

Build, test and change Orbyte. Back to the [README](../README.md); how to send a change is in
[CONTRIBUTING.md](../CONTRIBUTING.md).

## Build

Go 1.24 or newer, git and tmux.

```sh
git clone https://github.com/yashsrivastavv/orbyte.git
cd orbyte
go build -o bin/orbyte ./cmd/orbyte
```

The Go code uses only the standard library. The desktop board is plain HTML, CSS and JavaScript in
`internal/ui/static`, compiled into the binary: rebuild after changing it.

## Run a second Orbyte next to your own

Give it its own data folder, port and tmux socket, so it never touches your real crew:

```sh
export ORBYTE_DATA_DIR=/tmp/orbyte-dev ORBYTE_ADDR=127.0.0.1:7820 ORBYTE_TMUX_SOCKET=orbyte-dev
bin/orbyte start
```

`ORBYTE_AGENT_CMD` replaces `claude` with any command, which is how the tests run agents without an
account (see `scripts/fake-agent.sh`).

## Test

```sh
go vet ./... && go test -race ./...
gofmt -l .        # must print nothing
```

Tests that need tmux skip when it is missing. A change in behaviour comes with a test that fails
without it. UI changes: open the board, try the change in the light and dark themes, and check the
browser console for errors.

## Release

Maintainers run **Actions › Release** on GitHub. It builds the macOS app, the Debian packages, the
Linux archives, the Android app and `SHA256SUMS`, and publishes them as a GitHub release; installed
copies of Orbyte offer the update from there.
