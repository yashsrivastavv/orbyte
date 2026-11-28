package daemon

import (
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestCoreFeedEvents(t *testing.T) {
	var f coreFeed
	forge := domain.Session{ID: "m-1", Name: "Forge", Role: domain.RoleDev, Mission: "PAY-1", Activity: domain.ActivityActive}
	core := domain.Session{ID: "m-0", Name: "Core", Role: domain.RoleCore, Resident: true, Activity: domain.ActivityActive}
	if ev := f.events([]domain.Session{core, forge}, nil); len(ev) != 0 {
		t.Fatalf("first look reports nothing, got %v", ev)
	}
	forge.Activity, forge.Turns = domain.ActivityIdle, 1
	core.Activity = domain.ActivityIdle
	ev := f.events([]domain.Session{core, forge}, nil)
	if len(ev) != 1 || !strings.Contains(ev[0], "Forge (Dev, PAY-1) finished its turn") {
		t.Fatalf("turn: %v", ev)
	}
	forge.Activity = domain.ActivityBlocked
	if ev := f.events([]domain.Session{forge}, nil); len(ev) != 1 || !strings.Contains(ev[0], "waiting for input") {
		t.Fatalf("needs input: %v", ev)
	}
	forge.Activity = domain.ActivityIdle
	forge.PR = &domain.PullRequest{Provider: "gitlab", Number: 7, State: domain.PROpen, CI: domain.CIFailing}
	if ev := f.events([]domain.Session{forge}, nil); len(ev) != 1 || !strings.Contains(ev[0], "CI failed on MR !7") {
		t.Fatalf("ci: %v", ev)
	}
	if ev := f.events([]domain.Session{forge}, nil); len(ev) != 0 {
		t.Fatalf("no change, no event: %v", ev)
	}
	plan := domain.Plan{Key: "PAY-2", Status: domain.PlanDrafting}
	f.events(nil, []domain.Plan{plan})
	plan.Status, plan.Tasks = domain.PlanProposed, []domain.PlanTask{{ID: "t1"}}
	if ev := f.events(nil, []domain.Plan{plan}); len(ev) != 1 || !strings.Contains(ev[0], "Plan PAY-2 is ready for approval (1 tasks)") {
		t.Fatalf("plan: %v", ev)
	}
}
