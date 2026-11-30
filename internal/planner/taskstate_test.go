package planner

import (
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestTaskStateExitedDev(t *testing.T) {
	dev := domain.PlanTask{Role: domain.RoleDev}
	s := domain.Session{Name: "Anvil", Role: domain.RoleDev, Activity: domain.ActivityExited, RemoteURL: "git@github.com:a/b.git", Turns: 3}
	if st, note := taskState(dev, s, true); st != domain.TaskFailed || !strings.Contains(note, "exited before finishing") {
		t.Fatalf("unapproved: %s %q", st, note)
	}
	s.ApprovedHead = "abc123"
	if st, note := taskState(dev, s, true); st != domain.TaskDone || !strings.Contains(note, "after you approved") {
		t.Fatalf("approved: %s %q", st, note)
	}
}
