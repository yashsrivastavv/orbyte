package lifecycle

import (
	"context"
	"path/filepath"
	"testing"
	"time"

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

// A nested Claude Code (a hook, a plugin) reports its own end with this
// agent's id: with the terminal still open, the agent is not gone.
func TestAnOpenTerminalUndoesAFalseExit(t *testing.T) {
	ctx := context.Background()
	m, id := setup(t)
	at := time.Now()
	m.Now = func() time.Time { return at }
	m.ApplyHook(ctx, id, domain.ActivityExited, "")
	if s, _ := m.ApplyProbe(ctx, id, ProbeAlive); s.Activity != domain.ActivityExited {
		t.Fatal("its terminal may take a moment to close")
	}
	at = at.Add(exitGrace + time.Second)
	if s, _ := m.ApplyProbe(ctx, id, ProbeAlive); s.Activity != domain.ActivityStarting {
		t.Fatalf("still %s with its terminal open", s.Activity)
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

func TestApplyHookAttention(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := Manager{Store: st}
	_ = st.Create(ctx, domain.Session{ID: "a", Name: "Anvil", Activity: domain.ActivityActive})
	s, _ := m.ApplyHook(ctx, "a", domain.ActivityBlocked, "Wants to use Bash: make")
	if s.Attention != "Wants to use Bash: make" || s.Status() != domain.StatusNeedsInput {
		t.Fatalf("got %+v", s)
	}
	s, _ = m.ApplyHook(ctx, "a", domain.ActivityWaiting, "Claude needs your permission to use Bash")
	if s.Attention != "Wants to use Bash: make" || len(s.Events) != 1 {
		t.Fatalf("the specific reason should win: %q %d", s.Attention, len(s.Events))
	}
	s, _ = m.ApplyHook(ctx, "a", domain.ActivityActive, "")
	if s.Attention != "" {
		t.Fatalf("attention should clear: %q", s.Attention)
	}
	s, _ = m.ApplyHook(ctx, "a", domain.ActivityIdle, "")
	if s.Turns != 1 || len(s.Events) != 2 || s.Events[0].Kind != "needs" || s.Events[1].Kind != "turn" {
		t.Fatalf("events %+v turns %d", s.Events, s.Turns)
	}
}

func TestClearStaleWaiting(t *testing.T) {
	ctx := context.Background()
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	m := Manager{Store: st}
	_ = st.Create(ctx, domain.Session{ID: "old", Activity: domain.ActivityWaiting})
	_ = st.Create(ctx, domain.Session{ID: "real", Activity: domain.ActivityWaiting, Attention: "Pick one"})
	if n := m.ClearStaleWaiting(ctx); n != 1 {
		t.Fatalf("fixed %d", n)
	}
	if s, _ := st.Get(ctx, "real"); s.Activity != domain.ActivityWaiting {
		t.Fatal("a real request must stay")
	}
}
