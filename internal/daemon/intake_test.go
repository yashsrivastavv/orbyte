package daemon_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/notify"
	"github.com/yashsrivastavv/orbyte/internal/planner"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/settings"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// pushes records what was sent to a fake ntfy topic.
type pushes struct {
	mu    sync.Mutex
	items []string
}

func (p *pushes) server(t *testing.T) *httptest.Server {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.items = append(p.items, r.Header.Get("Title")+": "+string(b))
		p.mu.Unlock()
	}))
	t.Cleanup(ts.Close)
	return ts
}

func (p *pushes) all() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.items, "\n")
}

func TestJiraIntake(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-intake-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	prefs, _ := settings.Open(filepath.Join(data, "settings.json"))
	prefs.WithEnv(func(string) (string, bool) { return "", false })
	on := true
	if err := prefs.Save(settings.File{Jira: settings.Jira{AutoPlan: &on}}); err != nil {
		t.Fatal(err)
	}
	var ntfy pushes
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ft := &fakeTracker{issues: map[string]domain.Issue{"PAY-1": {Key: "PAY-1", Summary: "Old ticket"}}}
	srv := &daemon.Server{Log: log, Tracker: ft, IntakePath: filepath.Join(data, "intake.json"),
		Notifier: &notify.Notifier{NtfyURL: ntfy.server(t).URL},
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}, Settings: prefs,
			Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
			Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log, PlanDir: filepath.Join(data, "plans")}

	// A checkout of github.com/acme/api that Orbyte has worked in.
	api := gitRepo(t)
	exec.Command("git", "-C", api, "remote", "add", "origin", "git@github.com:acme/api.git").Run()
	apiTop, _ := workspace.RepoTop(ctx, api)
	st.CreatePlan(ctx, domain.Plan{Key: "OLD-1", RepoPath: apiTop, Status: domain.PlanDone})

	// Turning intake on records what is there; old tickets are not planned.
	srv.CheckJira(ctx)
	if plans, _ := st.ListPlans(ctx); len(plans) != 1 {
		t.Fatalf("an existing ticket was planned: %+v", plans)
	}

	// A new ticket that links to a known checkout is planned there.
	ft.issues["PAY-2"] = domain.Issue{Key: "PAY-2", Summary: "Rate-limit the API", Description: "In https://github.com/acme/api/blob/main/x.go"}
	// A new ticket without a repository waits for you.
	ft.issues["PAY-3"] = domain.Issue{Key: "PAY-3", Summary: "Fix the footer"}
	srv.CheckJira(ctx)
	p, err := st.GetPlan(ctx, "PAY-2")
	if err != nil || p.RepoPath != apiTop {
		t.Fatalf("PAY-2 not planned in the api checkout: %+v %v", p, err)
	}
	if _, err := st.GetPlan(ctx, "PAY-3"); err == nil {
		t.Fatal("PAY-3 has no repository and must not be planned")
	}
	if got := ntfy.all(); !strings.Contains(got, "New ticket PAY-3 needs a repository") {
		t.Fatalf("pushes: %q", got)
	}

	// Each ticket is taken once.
	srv.CheckJira(ctx)
	if plans, _ := st.ListPlans(ctx); len(plans) != 2 {
		t.Fatalf("plans after a second look: %d", len(plans))
	}
	if n := strings.Count(ntfy.all(), "PAY-3"); n != 1 {
		t.Fatalf("PAY-3 announced %d times", n)
	}

	// Turned off, nothing is taken; turned on again, it starts from then.
	off := false
	prefs.Save(settings.File{Jira: settings.Jira{AutoPlan: &off}})
	ft.issues["PAY-4"] = domain.Issue{Key: "PAY-4", Summary: "Later", Description: "https://github.com/acme/api"}
	srv.CheckJira(ctx)
	prefs.Save(settings.File{Jira: settings.Jira{AutoPlan: &on}})
	srv.CheckJira(ctx)
	if _, err := st.GetPlan(ctx, "PAY-4"); err == nil {
		t.Fatal("a ticket from while intake was off was planned")
	}
}
