package lifecycle

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

func setup(t *testing.T) (Manager, domain.SessionID) {
	t.Helper()
	st, err := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	if err != nil {
		t.Fatal(err)
	}
	id := domain.SessionID("m-1")
	if err := st.Create(context.Background(), domain.Session{ID: id, Activity: domain.ActivityStarting}); err != nil {
		t.Fatal(err)
	}
	return Manager{Store: st}, id
}

func TestFailedProbeIsNotDeath(t *testing.T) {
	ctx := context.Background()
	m, id := setup(t)
	for i := 0; i < 5; i++ {
		s, err := m.ApplyProbe(ctx, id, ProbeFailed)
		if err != nil {
			t.Fatal(err)
		}
		if s.Activity == domain.ActivityExited {
			t.Fatal("a failed probe must never mark the session exited")
		}
	}
	s, _ := m.ApplyProbe(ctx, id, ProbeAlive)
	if s.ProbeFailures != 0 {
		t.Fatal("an alive probe resets the failure count")
	}
	s, _ = m.ApplyProbe(ctx, id, ProbeDead)
	if s.Status() != domain.StatusExited {
		t.Fatalf("confirmed dead runtime should show exited, got %s", s.Status())
	}
}

func TestTerminatedIgnoresLaterReports(t *testing.T) {
	ctx := context.Background()
	m, id := setup(t)
	if _, err := m.MarkTerminated(ctx, id); err != nil {
		t.Fatal(err)
	}
	s, _ := m.ApplyActivity(ctx, id, domain.ActivityActive)
	if s.Status() != domain.StatusDone || s.Activity != domain.ActivityExited {
		t.Fatalf("late hook changed a terminated session: %+v", s)
	}
}
