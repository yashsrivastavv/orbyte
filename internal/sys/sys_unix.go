//go:build !windows

package sys

import (
	"context"
	"os/exec"
	"strings"
	"syscall"
)

func shellPath(exe string) string {
	if strings.ContainsAny(exe, " \t'\"\\$`&;()<>|*?[]#~!") {
		return posixQuote(exe)
	}
	return exe
}

// Detached makes a program outlive Orbyte.
func Detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// Restart replaces this process with exe. It returns only on failure.
func Restart(exe string, args, env []string) error { return syscall.Exec(exe, args, env) }

// Processes lists every process: its id, its parent's and its memory in KiB,
// one per line.
func Processes(ctx context.Context) ([]byte, error) {
	return exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,rss=").Output()
}
