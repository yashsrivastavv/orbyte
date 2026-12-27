package sys

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestProcesses(t *testing.T) {
	out, err := Processes(context.Background())
	if err != nil {
		t.Skip(err) // no ps here
	}
	for _, l := range strings.Split(string(out), "\n") {
		var pid, ppid, kb int
		if fmt.Sscan(l, &pid, &ppid, &kb); pid == os.Getpid() {
			if ppid != os.Getppid() || kb < 1000 {
				t.Errorf("%q", l)
			}
			return
		}
	}
	t.Error("this process is not listed")
}

func TestShellPath(t *testing.T) {
	if got := ShellPath("/usr/bin/orbyte"); got != "/usr/bin/orbyte" {
		t.Error(got)
	}
}
