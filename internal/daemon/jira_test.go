package daemon_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/client"
	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

type fakeTracker struct {
	issues      map[string]domain.Issue
	transitions []string
	comments    []string
}

func (f *fakeTracker) Search(_ context.Context, jql string, _ int) ([]domain.Issue, error) {
	var out []domain.Issue
	for _, i := range f.issues {
		out = append(out, i)
	}
	return out, nil
}
func (f *fakeTracker) Get(_ context.Context, key string) (domain.Issue, error) {
	i, ok := f.issues[strings.ToUpper(key)]
	if !ok {
		return domain.Issue{}, fmt.Errorf("jira: issue %s does not exist", key)
	}
	return i, nil
}
func (f *fakeTracker) Comment(_ context.Context, key, text string) error {
	f.comments = append(f.comments, key+": "+text)
	return nil
}
func (f *fakeTracker) Transition(_ context.Context, key, to string) error {
	f.transitions = append(f.transitions, key+" -> "+to)
	return nil
}

func TestSpawnFromJiraIssue(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "state.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-jira-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	ft := &fakeTracker{issues: map[string]domain.Issue{
		"PAY-142": {Key: "PAY-142", Summary: "Currency rounding on multi-leg refunds", Description: "Lose a paisa on 3 legs.", Status: "To Do"},
	}}
	srv := &daemon.Server{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{
			Store: st, Lifecycle: lifecycle.Manager{Store: st},
			Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
			Agent:     claudecode.Adapter{Command: []string{"sh", "-c", `printf '%s\n' "$0"; cat`}},
			OrbyteBin: "/x/orbyte",
		},
		Tracker: ft, DefaultJQL: "labels = orbyte", StartStatus: "In Progress",
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	repo := gitRepo(t)

	jql, issues, err := c.JiraIssues(ctx, "")
	if err != nil || jql != "labels = orbyte" || len(issues) != 1 {
		t.Fatalf("jira ls: %v %q %d", err, jql, len(issues))
	}

	s, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Issue: "pay-142", Prompt: "keep the public API unchanged"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Mission != "PAY-142" || !strings.HasPrefix(s.Prompt, "Jira ticket PAY-142: Currency rounding") ||
		!strings.Contains(s.Prompt, "keep the public API unchanged") {
		t.Fatalf("session from issue: %+v", s.Session)
	}
	if len(ft.transitions) != 1 || ft.transitions[0] != "PAY-142 -> In Progress" {
		t.Fatalf("transitions %v", ft.transitions)
	}
	if len(ft.comments) != 1 || !strings.Contains(ft.comments[0], "Orbyte · In progress") ||
		!strings.Contains(ft.comments[0], "Agent: Forge (Dev agent)") || !strings.Contains(ft.comments[0], "Branch: orbyte/") {
		t.Fatalf("comments %v", ft.comments)
	}

	// A QA spawn on the same ticket does not move the ticket again.
	if _, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Issue: "PAY-142", Role: "qa"}); err != nil {
		t.Fatal(err)
	}
	if len(ft.transitions) != 1 {
		t.Fatalf("QA spawn should not transition the ticket: %v", ft.transitions)
	}
	if _, err := c.Spawn(ctx, client.SpawnRequest{Repo: repo, Issue: "PAY-999"}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("unknown issue: %v", err)
	}
}

func TestJiraDisabledIsExplained(t *testing.T) {
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sessions: session.Manager{Store: st}, TrackerErr: fmt.Errorf("jira is not configured: set ORBYTE_JIRA_URL")}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	if _, _, err := c.JiraIssues(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "ORBYTE_JIRA_URL") {
		t.Fatalf("got %v", err)
	}
}
