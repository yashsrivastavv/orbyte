package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func diffRepo(t *testing.T) (string, func(args ...string) string, func(name, text string)) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "core.autocrlf", "false")
	write("a.txt", "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\n")
	write("old name.txt", strings.Repeat("keep this line\n", 20))
	write("gone.txt", "bye\n")
	write("pic.bin", "\x00\x01\x02")
	run("add", ".")
	run("commit", "-qm", "base")
	return dir, run, write
}

func file(t *testing.T, d Diff, path string) FileDiff {
	t.Helper()
	for _, f := range d.Files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("no %s in %+v", path, d.Files)
	return FileDiff{}
}

func TestDiffToShowsEveryKindOfChange(t *testing.T) {
	dir, run, write := diffRepo(t)
	run("checkout", "-q", "-b", "work")
	write("a.txt", "one\nTWO\nthree\nfour\nfive\nsix\nseven\neight\nnine\n")
	run("mv", "old name.txt", "new näme.txt")
	run("rm", "-q", "gone.txt")
	write("pic.bin", "\x00\x01\x03")
	run("add", ".")
	run("commit", "-qm", "work")
	write("dir/new.txt", "fresh\n") // not committed, not even added
	write("-- dashes.txt", "--- a/x\n+++ b/x\n")
	before := run("status", "--porcelain")

	d, err := DiffTo(context.Background(), dir, DiffOptions{Target: "main"})
	if err != nil {
		t.Fatal(err)
	}
	a := file(t, d, "a.txt")
	if a.Added != 2 || a.Deleted != 1 || a.Status != "modified" {
		t.Fatalf("a.txt: %+v", a)
	}
	var got []DiffLine
	for _, h := range a.Hunks {
		for _, l := range h.Lines {
			if l.Kind != " " {
				got = append(got, l)
			}
		}
	}
	want := []DiffLine{{"-", 2, 0, "two"}, {"+", 0, 2, "TWO"}, {"+", 0, 9, "nine"}}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("lines: %+v", got)
	}
	if f := file(t, d, "new näme.txt"); f.Status != "renamed" || f.OldPath != "old name.txt" {
		t.Fatalf("rename: %+v", f)
	}
	if f := file(t, d, "gone.txt"); f.Status != "deleted" || f.Deleted != 1 {
		t.Fatalf("deleted: %+v", f)
	}
	if f := file(t, d, "pic.bin"); !f.Binary {
		t.Fatalf("binary: %+v", f)
	}
	if f := file(t, d, "dir/new.txt"); f.Status != "added" || f.Added != 1 {
		t.Fatalf("new file: %+v", f)
	}
	if f := file(t, d, "-- dashes.txt"); f.Added != 2 || f.Hunks[0].Lines[1].Text != "+++ b/x" {
		t.Fatalf("lines that look like headers: %+v", f)
	}
	if now := run("status", "--porcelain"); now != before {
		t.Fatalf("the agent's index changed:\n%s\nwas\n%s", now, before)
	}

	// One file, with more around it.
	one, err := DiffTo(context.Background(), dir, DiffOptions{Target: "main", Path: "a.txt", Context: 50})
	if err != nil || len(one.Files) != 1 || len(one.Files[0].Hunks) != 1 || len(one.Files[0].Hunks[0].Lines) != 10 {
		t.Fatalf("one file: %v %+v", err, one)
	}

	// A file's signature changes with its changes only.
	write("dir/new.txt", "fresher\n")
	d2, _ := DiffTo(context.Background(), dir, DiffOptions{Target: "main"})
	if file(t, d2, "dir/new.txt").Sig == file(t, d, "dir/new.txt").Sig || file(t, d2, "a.txt").Sig != a.Sig {
		t.Fatal("signatures do not follow the changes")
	}
}

func TestDiffToLeavesOutWhatAMergeBroughtIn(t *testing.T) {
	dir, run, write := diffRepo(t)
	run("checkout", "-q", "-b", "work")
	write("mine.txt", "mine\n")
	run("add", ".")
	run("commit", "-qm", "mine")
	first := run("rev-parse", "HEAD")
	run("checkout", "-q", "-b", "newer", "main") // a release main here does not have yet
	write("theirs.txt", "theirs\n")
	run("add", ".")
	run("commit", "-qm", "theirs")
	run("checkout", "-q", "work")
	run("merge", "-q", "--no-edit", "newer")
	write("later.txt", "later\n")
	run("add", ".")
	run("commit", "-qm", "later")

	d, err := DiffTo(context.Background(), dir, DiffOptions{Target: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 2 || d.Files[0].Path != "later.txt" || d.Files[1].Path != "mine.txt" {
		t.Fatalf("with the merge: %+v", d.Files)
	}
	// Since your last look: only what came after it, still without the merge.
	d, err = DiffTo(context.Background(), dir, DiffOptions{Target: "main", Since: first})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 1 || d.Files[0].Path != "later.txt" {
		t.Fatalf("since the first commit: %+v", d.Files)
	}
}

func TestDiffToCutsHugeFiles(t *testing.T) {
	dir, _, write := diffRepo(t)
	write("big.txt", strings.Repeat("x\n", maxDiffFileLines+500))
	write("min.js", strings.Repeat("y", 300000))
	d, err := DiffTo(context.Background(), dir, DiffOptions{Target: "main"})
	if err != nil {
		t.Fatal(err)
	}
	f := file(t, d, "big.txt")
	if !f.Cut || f.Added != maxDiffFileLines+500 || len(f.Hunks[0].Lines) != maxDiffFileLines {
		t.Fatalf("big: cut %v added %d", f.Cut, f.Added)
	}
	if l := file(t, d, "min.js").Hunks[0].Lines[0].Text; len(l) > maxDiffLineLen+8 {
		t.Fatalf("a %d byte line was kept whole", len(l))
	}
}
