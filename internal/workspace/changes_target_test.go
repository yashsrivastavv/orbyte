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

// Continuing an existing MR, the agent merged the latest release into its
// branch (release had moved on, and this copy of origin/release is older than
// what was merged), then committed one fix. Its work is that one commit and a
// merge: not the release commits the merge brought in, and not their lines.
func TestChangesToLeavesOutWhatAMergeBroughtIn(t *testing.T) {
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
	run("init", "-q", "-b", "release")
	write("a.txt", "a\n")
	run("add", ".")
	run("commit", "-qm", "base")
	run("checkout", "-q", "-b", "orbyte/mr")
	write("mr.go", "package mr\n// earlier MR work\n")
	run("add", ".")
	run("commit", "-qm", "earlier MR commit")
	since := run("rev-parse", "HEAD") // where this agent picked the MR up
	run("checkout", "-q", "release")
	run("branch", "-f", "stale-release") // the target ref as this clone knows it
	for i := 0; i < 3; i++ {
		write(fmt.Sprintf("rel%d.txt", i), strings.Repeat("r\n", 300))
		run("add", ".")
		run("commit", "-qm", fmt.Sprintf("someone else's release work %d", i))
	}
	run("checkout", "-q", "orbyte/mr")
	run("merge", "-q", "--no-edit", "release")
	write("mr.go", "package mr\n// earlier MR work\n// review fix\n")
	run("add", ".")
	run("commit", "-qm", "Address review")

	for _, target := range []string{"release", "stale-release"} {
		ch, err := ChangesTo(ctx, dir, target, since)
		if err != nil {
			t.Fatal(err)
		}
		if len(ch.Commits) != 1 || !strings.HasSuffix(ch.Commits[0], "Address review") || len(ch.Merges) != 1 {
			t.Fatalf("%s: commits %v merges %v", target, ch.Commits, ch.Merges)
		}
		if len(ch.Files) != 1 || ch.Files[0].Path != "mr.go" || ch.Added != 1 || ch.Deleted != 0 {
			t.Fatalf("%s: files %+v +%d -%d", target, ch.Files, ch.Added, ch.Deleted)
		}
	}
	// Not committed yet counts too.
	write("mr.go", "package mr\n// earlier MR work\n// review fix\n// more\n")
	ch, _ := ChangesTo(ctx, dir, "release", since)
	if ch.Added != 2 || !ch.Dirty {
		t.Fatalf("uncommitted: +%d dirty=%v", ch.Added, ch.Dirty)
	}
}
