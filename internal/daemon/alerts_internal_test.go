package daemon

import (
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestAlertsOnChangesOnly(t *testing.T) {
	var f alertFeed
	link := func(p string) string { return "https://phone" + p }
	bolt := domain.Session{ID: "b1", Name: "Bolt", Mission: "PAY-149", Activity: domain.ActivityActive}
	plan := domain.Plan{Key: "PAY-151", Status: domain.PlanDrafting}
	if n := f.notes([]domain.Session{bolt}, []domain.Plan{plan}, link); len(n) != 0 {
		t.Fatalf("first look must be quiet: %+v", n)
	}
	bolt.Activity, bolt.Attention = domain.ActivityBlocked, "Wants to use Bash: make migrate"
	plan.Status, plan.Summary = domain.PlanProposed, "Idempotency keys"
	n := f.notes([]domain.Session{bolt}, []domain.Plan{plan}, link)
	if len(n) != 2 || n[0].Title != "Bolt needs you" || !strings.Contains(n[0].Body, "make migrate") || !n[0].Urgent ||
		n[0].Link != "https://phone/m/b1" || n[1].Title != "Plan PAY-151 needs your review" {
		t.Fatalf("notes %+v", n)
	}
	if n := f.notes([]domain.Session{bolt}, []domain.Plan{plan}, link); len(n) != 0 {
		t.Fatalf("no change, no note: %+v", n)
	}
	bolt.Activity, bolt.Attention = domain.ActivityIdle, ""
	bolt.PR = &domain.PullRequest{Number: 9, Title: "Paginate", State: domain.PROpen, CI: domain.CIPassing}
	if n := f.notes([]domain.Session{bolt}, nil, link); len(n) != 1 || n[0].Title != "Ready to merge: Paginate" {
		t.Fatalf("ready: %+v", n)
	}
	bolt.PR = nil
	bolt.Activity = domain.ActivityExited
	if n := f.notes([]domain.Session{bolt}, nil, link); len(n) != 1 || n[0].Title != "Bolt stopped" {
		t.Fatalf("exited: %+v", n)
	}
}
