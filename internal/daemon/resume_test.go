package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestLimitOnScreen(t *testing.T) {
	now := time.Date(2027, 1, 2, 14, 0, 0, 0, time.Local)
	for name, c := range map[string]struct {
		screen      string
		hit, itself bool
		resets      time.Time
	}{
		"waits by itself": {"● Working on it\n\nUsage limit reached · limit resets 3:45pm\nContinuing automatically at 3:45pm · esc to cancel\n", true, true, now.Add(105 * time.Minute)},
		"set to continue": {"  Usage limit reached · set to continue automatically at 3:45pm", true, true, time.Time{}},
		"cancelled":       {"  ⎿  You've hit your session limit · resets 3:45pm\n  Continuing automatically at 3:45pm\n  Automatic continue cancelled\n", true, false, now.Add(105 * time.Minute)},
		"wrapping up":     {"Usage limit reached · wrapping up · limit resets 3:45pm · clau.de/wrap-up", false, false, time.Time{}},
		"talks about it":  {"● I added a test for “You've hit your session limit”.\n❯ ", false, false, time.Time{}},
		"scrolled away":   {"You've hit your session limit · resets 3:45pm\n" + strings.Repeat("line\n", 30), false, false, time.Time{}},
	} {
		_, resets, itself, hit := limitOnScreen(c.screen, now)
		if hit != c.hit || itself != c.itself || (!c.resets.IsZero() && !resets.Equal(c.resets)) {
			t.Errorf("%s: hit %v itself %v resets %v", name, hit, itself, resets)
		}
	}
}

func TestCutOffByRestart(t *testing.T) {
	began := time.Now()
	gone := func(id string, at time.Time, cut bool) domain.Session {
		return domain.Session{ID: domain.SessionID(id), Runtime: id, Activity: domain.ActivityExited, ActivityAt: at, CutOff: cut}
	}
	old, last := began.Add(-48*time.Hour), began.Add(-10*time.Minute)
	paused := gone("paused", began, true)
	paused.Paused = &domain.Pause{Kind: domain.PauseLimit, Until: began.Add(time.Hour)}
	stopped := gone("stopped", began, true)
	stopped.Terminated = true
	all := []domain.Session{
		gone("busy", began.Add(time.Second), true),
		gone("last words", last.Add(-3*time.Second), true), // its "session ended" came as the computer shut down
		gone("idle", began.Add(time.Second), false),
		gone("long ago", old, true), paused, stopped,
	}
	var ids []string
	for _, x := range cutOffByRestart(all, began, last) {
		ids = append(ids, string(x.ID))
	}
	if got := strings.Join(ids, ","); got != "busy,last words" {
		t.Fatalf("opened again: %s", got)
	}
	// One agent still there: no restart happened.
	all = append(all, domain.Session{ID: "here", Runtime: "here", Activity: domain.ActivityIdle})
	if got := cutOffByRestart(all, began, last); len(got) != 0 {
		t.Fatalf("with an agent still running: %v", got)
	}
}

func TestAskMessage(t *testing.T) {
	msg, logged := askMessage("Nearly there.", []domain.LineComment{
		{Path: "a/b.go", Line: 12, From: 10, Code: "x := 1\ny := 2", Text: "Name these.\nPlease."},
		{Path: "a/b.go", Side: "old", Line: 3, Code: "close()", Text: "Keep this."},
		{Path: "c.md", Text: "Too long."},
	}, true)
	for _, want := range []string{"Before this goes to QA or Review", "\nNearly there.\n", "1. a/b.go:10-12\n   > x := 1\n   > y := 2\n   Name these.\n   Please.",
		"2. a/b.go:3 (in the version before your change: a line you removed)", "3. c.md\n   Too long.", "for each numbered comment"} {
		if !strings.Contains(msg, want) {
			t.Errorf("no %q in\n%s", want, msg)
		}
	}
	if logged != "Asked for changes with 3 comments on 2 files: Nearly there." {
		t.Errorf("logged %q", logged)
	}
	if _, err := cleanComments([]domain.LineComment{{Path: "a", Text: " "}}); err == nil {
		t.Error("an empty comment was taken")
	}
}
