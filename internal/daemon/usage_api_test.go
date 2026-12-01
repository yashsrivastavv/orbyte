package daemon

import (
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestUsageReport(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	sp := func(tok int64, cost float64) domain.Spend {
		return domain.Spend{Tokens: tok, CostUSD: cost, Messages: 1}
	}
	bolt := domain.Session{ID: "b", Name: "Bolt", Role: domain.RoleDev, Mission: "PAY-1", RepoPath: "/src/payments-api",
		Transcripts: map[string]domain.Usage{"t": {Messages: 3, Input: 300, CostUSD: 3,
			Days:    map[string]domain.Spend{"2026-12-02": sp(100, 1), "2026-12-01": sp(100, 1), "2026-10-01": sp(100, 1)},
			ByModel: map[string]domain.Spend{"claude-opus-5-5": {Tokens: 300, CostUSD: 3, Messages: 3}}}}}
	lens := domain.Session{ID: "l", Name: "Lens", Role: domain.RoleReview, Mission: "PAY-1", RepoPath: "/src/payments-api",
		Transcripts: map[string]domain.Usage{"t": {Messages: 1, Input: 50, CostUSD: 0.5,
			Days:    map[string]domain.Spend{"2026-12-02": sp(50, 0.5)},
			ByModel: map[string]domain.Spend{"claude-sonnet-5-5": sp(50, 0.5)}}}}
	// Recorded before daily figures: counts on its last active day, no cost.
	old := domain.Session{ID: "o", Name: "Old", Role: domain.RoleQA, ActivityAt: now.Add(-time.Hour),
		Transcripts: map[string]domain.Usage{"t": {Messages: 2, Input: 70, Output: 30}}}
	r := usageReport([]domain.Session{bolt, lens, old}, 7, now)
	if r.Agents != 3 || r.Tokens != 100+100+50+100 || r.CostUSD != 2.5 || len(r.ByDay) != 7 {
		t.Fatalf("report %+v", r)
	}
	if last := r.ByDay[6]; last.Key != "2026-12-02" || last.Tokens != 100+50+100 {
		t.Fatalf("today %+v", last)
	}
	if r.ByAgent[0].Label != "Bolt" || r.ByAgent[0].CostUSD != 2 || r.ByAgent[0].Project != "payments-api" {
		t.Fatalf("agents %+v", r.ByAgent)
	}
	if len(r.ByMission) != 1 || r.ByMission[0].CostUSD != 2.5 || r.ByProject[0].Key != "payments-api" {
		t.Fatalf("missions %+v projects %+v", r.ByMission, r.ByProject)
	}
	// Bolt's model share is scaled to the window (2 of its 3 days).
	for _, m := range r.ByModel {
		if m.Key == "claude-opus-5-5" && (m.Tokens != 200 || m.CostUSD != 2) {
			t.Fatalf("model %+v", m)
		}
	}
}
