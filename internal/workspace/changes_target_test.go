package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The MR targets release, which is far ahead of master. The agent's branch
// started from master and was rebased onto release: its changes are its own
// 2 commits, not everything release has that master doesn't.
func TestChangesToMeasuresAgainstTheTargetBranch(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, body string) { os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644) }
	run("init", "-q", "-b", "master")
	write("a.txt", "a\n")
	run("add", ".")
	run("commit", "-qm", "base")
	start := run("rev-parse", "HEAD") // where the agent started (master)
	run("checkout", "-q", "-b", "release")
	for i := 0; i < 40; i++ { // release moves far ahead of master
		write(fmt.Sprintf("rel%d.txt", i), strings.Repeat("x\n", 50))
		run("add", ".")
		run("commit", "-qm", fmt.Sprintf("release work %d", i))
	}
	run("checkout", "-q", "-b", "orbyte/abc")
	write("feature.go", "package f\n// one\n// two\n")
	run("add", ".")
	run("commit", "-qm", "the change")
	write("feature_test.go", "package f\n")
	run("add", ".")
	run("commit", "-qm", "review fixes")

	ch, err := ChangesTo(ctx, dir, "release", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Commits) != 2 || len(ch.Files) != 2 || ch.Added != 4 {
		t.Fatalf("against release: %d commits, %d files, +%d", len(ch.Commits), len(ch.Files), ch.Added)
	}
	// What the old code did: measure from where the agent started.
	old, _ := BranchChanges(ctx, dir, start)
	if len(old.Commits) <= 2 {
		t.Fatalf("the test does not reproduce the bug: %d commits", len(old.Commits))
	}
	// Continuing an existing PR: since narrows it to the agent's own work.
	mid := run("rev-parse", "HEAD~1")
	ch, _ = ChangesTo(ctx, dir, "release", mid)
	if len(ch.Commits) != 1 || ch.Files[0].Path != "feature_test.go" {
		t.Fatalf("since: %+v", ch)
	}
	// A since that isn't after the target's merge base is ignored.
	ch, _ = ChangesTo(ctx, dir, "release", start)
	if len(ch.Commits) != 2 {
		t.Fatalf("stale since used: %d commits", len(ch.Commits))
	}
}
