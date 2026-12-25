package domain

import (
	"strings"
	"testing"
)

func TestTaskTitle(t *testing.T) {
	cont := "This continues an existing merge request: http://gitlab.example.com/a/b/-/merge_requests/1739 (branch orbyte/m-1). Do not open a new merge request."
	for in, want := range map[string]string{
		"Fix rounding\n\nDetails": "Fix rounding",
		cont + "\n\nMission NCS-13640, task t1: Fix cohort split\n\nLong":               "Fix cohort split",
		cont + "\n\nAdd a retry to the uploader":                                        "Add a retry to the uploader",
		"Note from Orbyte: MR x is already merged.\n\nJira ticket PAY-1: Round refunds": "Round refunds",
		"## Clean up logs": "Clean up logs",
		cont:               "This continues an existing merge request: http://gitlab.example.com/a/b/-/merge_requests/1739 (branch…",
	} {
		if got := TaskTitle(in); got != want {
			t.Errorf("TaskTitle(%.60q) = %q, want %q", in, got, want)
		}
	}
	long := TaskTitle(strings.Repeat("médium word ", 40))
	if n := len([]rune(long)); n > MaxTitle+1 || !strings.HasSuffix(long, "…") {
		t.Errorf("long title: %d %q", n, long)
	}
}
