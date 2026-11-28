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
	"github.com/yashsrivastavv/orbyte/internal/planner"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

func TestCorePlanApprovedAndRunInOrder(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-plan-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &daemon.Server{Log: log, Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	var devStarts []string
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log, PlanDir: filepath.Join(data, "plans"),
		OnDevStart: func(_ context.Context, s domain.Session) { devStarts = append(devStarts, s.Name) }}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	repo := gitRepo(t)
	lc := lifecycle.Manager{Store: st}
	turn := func(id domain.SessionID) { // the agent works, then finishes its turn
		lc.ApplyActivity(ctx, id, domain.ActivityActive)
		lc.ApplyActivity(ctx, id, domain.ActivityIdle)
	}

	p, err := c.StartPlan(ctx, repo, "", "Add idempotency keys to the refund endpoint", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != domain.PlanDrafting || !strings.HasPrefix(p.Key, "P-") || p.Core == "" {
		t.Fatalf("started plan %+v", p)
	}
	core, _ := c.Get(ctx, string(p.Core))
	if core.Role != domain.RoleCore || core.Name != "Planner" || !strings.Contains(core.Prompt, "orbyte plan submit "+filepath.Join(data, "plans", p.Key+".json")) {
		t.Fatalf("core session %+v", core.Session)
	}

	if _, err := c.SubmitPlan(ctx, string(p.Core), `{"summary":"x","tasks":[{"id":"t1","role":"qa","title":"a","prompt":"b"}]}`); err == nil ||
		!strings.Contains(err.Error(), "must depend on a dev task") {
		t.Fatalf("invalid plan should be refused with a reason, got %v", err)
	}
	if _, err := c.SubmitPlan(ctx, "m-stranger", `{"tasks":[]}`); err == nil {
		t.Fatal("only Core may submit")
	}
	plan := `{"summary":"Store a key per refund request and return the first result on retries.",
	  "tasks":[
	    {"id":"t1","role":"dev","title":"Idempotency keys","prompt":"Add an Idempotency-Key header to POST /refunds."},
	    {"id":"t2","role":"qa","title":"Retry tests","prompt":"Send the same key twice; expect one refund.","dependsOn":["t1"]},
	    {"id":"t3","role":"review","title":"Review","prompt":"Check key expiry and storage.","dependsOn":["t1"]}]}`
	p, err = c.SubmitPlan(ctx, string(p.Core), plan)
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != domain.PlanProposed || len(p.Tasks) != 3 {
		t.Fatalf("proposed plan %+v", p)
	}
	if all, _ := c.List(ctx); len(all) != 1 {
		t.Fatal("no agent may start before approval")
	}

	// Revise: the feedback reaches Core's terminal and the plan goes back to drafting.
	p, err = c.PlanAction(ctx, p.Key, "revise", "Also cover the refunds list endpoint")
	if err != nil || p.Status != domain.PlanDrafting || p.Revisions != 1 {
		t.Fatalf("revise: %v %+v", err, p)
	}
	var screen string
	for i := 0; i < 40 && !strings.Contains(screen, "refunds list endpoint"); i++ {
		time.Sleep(50 * time.Millisecond)
		screen, _ = rt.Capture(ctx, core.Runtime)
	}
	if !strings.Contains(screen, "Also cover the refunds list endpoint") {
		t.Fatalf("Core did not get the feedback:\n%s", screen)
	}
	if _, err := c.SubmitPlan(ctx, string(p.Core), plan); err != nil {
		t.Fatal(err)
	}

	p, err = c.PlanAction(ctx, p.Key, "approve", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != domain.PlanApproved || p.Tasks[0].Status != domain.TaskRunning || p.Tasks[1].Status != domain.TaskPending {
		t.Fatalf("after approve %+v", p.Tasks)
	}
	if c2, _ := c.Get(ctx, string(p.Core)); !c2.Terminated {
		t.Fatal("Core should stop once its plan is approved")
	}
	if len(devStarts) != 1 || devStarts[0] != "Forge" {
		t.Fatalf("dev start hook %v", devStarts)
	}

	turn(p.Tasks[0].Session) // Forge finishes (no code host in this test: a finished turn counts)
	srv.Reap(ctx)
	p, _ = c.Plan(ctx, p.Key)
	if p.Tasks[0].Status != domain.TaskDone || p.Tasks[1].Status != domain.TaskRunning || p.Tasks[2].Status != domain.TaskRunning {
		t.Fatalf("after dev done %+v", p.Tasks)
	}
	forge, _ := c.Get(ctx, string(p.Tasks[0].Session))
	qa, _ := c.Get(ctx, string(p.Tasks[1].Session))
	if qa.Role != domain.RoleQA || qa.ReviewOf != forge.ID || !strings.Contains(qa.Prompt, "Send the same key twice") {
		t.Fatalf("QA task agent %+v", qa.Session)
	}
	turn(p.Tasks[1].Session)
	turn(p.Tasks[2].Session)
	srv.Reap(ctx)
	if p, _ = c.Plan(ctx, p.Key); p.Status != domain.PlanDone || p.CompletedAt == nil {
		t.Fatalf("plan should be done: %+v", p)
	}
}

func TestSkipQAAndReview(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-skip-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &daemon.Server{Log: log, Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log, PlanDir: filepath.Join(data, "plans")}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	repo := gitRepo(t)

	if _, err := c.StartPlan(ctx, repo, "", "x", []string{"dev"}); err == nil {
		t.Fatal("only qa and review can be skipped")
	}
	p, err := c.StartPlan(ctx, repo, "", "Small copy change", []string{"qa"})
	if err != nil {
		t.Fatal(err)
	}
	planner, _ := c.Get(ctx, string(p.Core))
	if !strings.Contains(planner.Prompt, `chose to skip QA for this mission: do not include any "qa" tasks`) {
		t.Fatalf("planner not told to skip QA:\n%s", planner.Prompt)
	}
	withQA := `{"summary":"s","tasks":[{"id":"t1","role":"dev","title":"a","prompt":"b"},{"id":"t2","role":"qa","title":"c","prompt":"d","dependsOn":["t1"]}]}`
	if _, err := c.SubmitPlan(ctx, string(p.Core), withQA); err == nil || !strings.Contains(err.Error(), "chose to skip QA") {
		t.Fatalf("QA task should be refused, got %v", err)
	}
	full := `{"summary":"s","tasks":[{"id":"t1","role":"dev","title":"a","prompt":"b"},{"id":"t3","role":"review","title":"e","prompt":"f","dependsOn":["t1"]}]}`
	if _, err := c.SubmitPlan(ctx, string(p.Core), full); err != nil {
		t.Fatal(err)
	}
	p, err = c.PlanAction(ctx, p.Key, "skip", "review")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Tasks) != 1 || p.Tasks[0].Role != domain.RoleDev || len(p.Skip) != 2 {
		t.Fatalf("after skip review: %+v skip=%v", p.Tasks, p.Skip)
	}
	if p, err = c.PlanAction(ctx, p.Key, "approve", ""); err != nil || p.Tasks[0].Status != domain.TaskRunning {
		t.Fatalf("approve: %v %+v", err, p)
	}
	if _, err := c.PlanAction(ctx, p.Key, "skip", "qa"); err == nil {
		t.Fatal("skip after approval should be refused")
	}
}
