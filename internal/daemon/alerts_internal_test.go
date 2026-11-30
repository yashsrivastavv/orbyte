package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/notify"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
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

// A question Core may answer waits before it alerts you; one Core answered
// never alerts; nothing is sent while the app's window is in front.
func TestAlertWaitsForCoreAndFocus(t *testing.T) {
	var mu sync.Mutex
	var got []string
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Header.Get("Title"))
		mu.Unlock()
	}))
	defer ntfy.Close()
	sent := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), got...) }
	st, err := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), CoreLive: true,
		Notifier: &notify.Notifier{NtfyURL: ntfy.URL}, Sessions: session.Manager{Store: st}}
	ctx := context.Background()
	bolt := domain.Session{ID: "b1", Name: "Bolt", Role: domain.RoleDev, Activity: domain.ActivityActive}
	s.alert(ctx, []domain.Session{bolt}) // first look

	bolt.Activity, bolt.Attention = domain.ActivityBlocked, "Wants to use Bash: make migrate"
	s.alert(ctx, []domain.Session{bolt})
	if len(sent()) != 0 {
		t.Fatalf("sent before Core had a chance: %v", sent())
	}
	// Core answers it: the held note is dropped.
	bolt.Activity, bolt.Attention = domain.ActivityActive, ""
	s.alert(ctx, []domain.Session{bolt})
	// A second question nobody answers alerts once the wait is over.
	bolt.Activity, bolt.Attention = domain.ActivityBlocked, "Wants to use Bash: rm -rf build"
	s.alert(ctx, []domain.Session{bolt})
	v, _ := s.held.Load("b1")
	h := v.(heldNote)
	h.due = time.Now().Add(-time.Second)
	s.held.Store("b1", h)
	s.alert(ctx, []domain.Session{bolt})
	if g := sent(); len(g) != 1 || g[0] != "Bolt needs you" {
		t.Fatalf("after the wait: %v", g)
	}

	// With the window in front, nothing goes out.
	s.uiFocus.Store(time.Now())
	bolt.Activity, bolt.Attention = domain.ActivityExited, ""
	s.alert(ctx, []domain.Session{bolt})
	if g := sent(); len(g) != 1 {
		t.Fatalf("sent while focused: %v", g)
	}
	// Without live updates nothing waits.
	s.uiFocus.Store(time.Time{})
	s.CoreLive = false
	zip := domain.Session{ID: "z1", Name: "Zip", Role: domain.RoleDev, Activity: domain.ActivityActive}
	s.alert(ctx, []domain.Session{zip})
	zip.Activity, zip.Attention = domain.ActivityBlocked, "Wants to edit main.go"
	s.alert(ctx, []domain.Session{zip})
	if g := sent(); len(g) != 2 || g[1] != "Zip needs you" {
		t.Fatalf("not live: %v", g)
	}
}
