package domain

import "testing"

func TestSignOffLine(t *testing.T) {
	so := SignOff{Commits: []string{"a1 Address review"}, Merges: []string{"b2 Merge release"}, Added: 120, Deleted: 30}
	if got := so.Line(6); got != "1 commit and a merge, 6 files, +120 −30" {
		t.Fatal(got)
	}
	so = SignOff{Commits: []string{"a", "b"}, More: 1, Dirty: true, Added: 1}
	if got := so.Line(-1); got != "3 commits, some not committed, +1 −0" {
		t.Fatal(got)
	}
}
