package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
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

	p, err := c.StartPlan(ctx, repo, "", "Add idempotency keys to the refund endpoint", nil, false)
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

	if _, err := c.StartPlan(ctx, repo, "", "x", []string{"dev"}, false); err == nil {
		t.Fatal("only qa and review can be skipped")
	}
	p, err := c.StartPlan(ctx, repo, "", "Small copy change", []string{"qa"}, false)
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

// A ticket that links to another repository is not planned in this one: the
// answer names the repository and the known checkout of it.
func TestPlanRefusesAnotherRepository(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &daemon.Server{Log: log, Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: tmux.Runtime{Socket: "orbyte-unused"},
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log, PlanDir: filepath.Join(data, "plans")}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	profile, portfolio := gitRepo(t), gitRepo(t)
	for dir, remote := range map[string]string{profile: "git@github.com:yashsrivastavv/yashsrivastavv.git", portfolio: "https://github.com/yashsrivastavv/yashsportfolio"} {
		if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", remote).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	portfolioTop, _ := workspace.RepoTop(ctx, portfolio)
	// Orbyte has planned in the portfolio checkout before.
	if err := st.CreatePlan(ctx, domain.Plan{Key: "OLD-1", RepoPath: portfolioTop, Status: domain.PlanDone}); err != nil {
		t.Fatal(err)
	}

	_, err := c.StartPlan(ctx, profile, "", "Redesign the hero of https://github.com/yashsrivastavv/yashsportfolio", nil, false)
	if err == nil || !strings.Contains(err.Error(), "points to github.com/yashsrivastavv/yashsportfolio") ||
		!strings.Contains(err.Error(), "Plan it in "+portfolioTop) {
		t.Fatalf("want a refusal naming the right checkout, got %v", err)
	}
	if plans, _ := c.Plans(ctx); len(plans) != 1 {
		t.Fatalf("a refused plan was stored: %+v", plans)
	}
	res, err := c.Repos(ctx, "")
	if err != nil || len(res.Repos) != 1 || res.Repos[0].Remote != "github.com/yashsrivastavv/yashsportfolio" || res.Repos[0].Name != "yashsportfolio" {
		t.Fatalf("repos = %+v, %v", res, err)
	}
}

// Stopping or deleting a plan's agent yourself cancels its task and, with
// nothing else left to run, the plan: no "failed" plan, so no alarm.
func TestPlanCancelledWhenYouStopItsAgents(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-cancel-%d", time.Now().UnixNano())}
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

	run := func(goal string) domain.Plan {
		p, err := c.StartPlan(ctx, repo, "", goal, []string{"qa", "review"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.SubmitPlan(ctx, string(p.Core), `{"summary":"s","tasks":[{"id":"t1","role":"dev","title":"a","prompt":"b"},{"id":"t2","role":"dev","title":"c","prompt":"d","dependsOn":["t1"]}]}`); err != nil {
			t.Fatal(err)
		}
		p, err = c.PlanAction(ctx, p.Key, "approve", "")
		if err != nil || p.Tasks[0].Status != domain.TaskRunning {
			t.Fatalf("approve: %v %+v", err, p)
		}
		return p
	}

	// Deleted.
	p := run("Delete me")
	if _, err := c.Delete(ctx, string(p.Tasks[0].Session), true); err != nil {
		t.Fatal(err)
	}
	srv.Reap(ctx)
	p, _ = c.Plan(ctx, p.Key)
	if p.Status != domain.PlanRejected || p.Tasks[0].Status != domain.TaskCancelled || p.Tasks[0].Note != "You deleted its agent" ||
		p.Tasks[1].Status != domain.TaskPending {
		t.Fatalf("after delete: %s %+v", p.Status, p.Tasks)
	}

	// Stopped.
	p = run("Stop me")
	if _, err := c.Kill(ctx, string(p.Tasks[0].Session), false); err != nil {
		t.Fatal(err)
	}
	srv.Reap(ctx)
	p, _ = c.Plan(ctx, p.Key)
	if p.Status != domain.PlanRejected || p.Tasks[0].Status != domain.TaskCancelled || !strings.Contains(p.Tasks[0].Note, "You stopped Forge") {
		t.Fatalf("after stop: %s %+v", p.Status, p.Tasks)
	}
}

// Asking twice for the same task (a double click, a resent request) does not
// start a second planner.
func TestPlanSameTaskTwiceRefused(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &daemon.Server{Log: log, Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: tmux.Runtime{Socket: "orbyte-unused"},
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log, PlanDir: filepath.Join(data, "plans")}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	repo := gitRepo(t)
	top, _ := workspace.RepoTop(ctx, repo)
	if err := st.CreatePlan(ctx, domain.Plan{Key: "P-1", RepoPath: top, Ticket: "Add a  health endpoint", Status: domain.PlanProposed}); err != nil {
		t.Fatal(err)
	}
	_, err := c.StartPlan(ctx, repo, "", "add a health endpoint", nil, false)
	if err == nil || !strings.Contains(err.Error(), "P-1") {
		t.Fatalf("want a refusal naming P-1, got %v", err)
	}
	if plans, _ := c.Plans(ctx); len(plans) != 1 {
		t.Fatalf("a second plan was stored: %d", len(plans))
	}
}

// Cloning a repository from its address: it lands under <data>/repos, shows
// in the repository list, and asking again does not clone a second time.
func TestCloneRepositoryFromItsAddress(t *testing.T) {
	ctx := context.Background()
	// The data folder is reached through a link, as macOS's temp folder is
	// (/var -> /private/var): the clone and the list must agree on its path.
	data := filepath.Join(t.TempDir(), "data")
	if err := os.Symlink(t.TempDir(), data); err != nil {
		t.Fatal(err)
	}
	// https://example.test/acme/api.git is served from a local repository.
	src := gitRepo(t)
	gitcfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(gitcfg, []byte("[url \""+filepath.ToSlash(src)+"\"]\n\tinsteadOf = https://example.test/acme/api.git\n"), 0o600)
	t.Setenv("GIT_CONFIG_GLOBAL", gitcfg)

	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &daemon.Server{Log: log, Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
		Worktrees: workspace.Manager{Root: filepath.Join(data, "worktrees")}}}
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log, PlanDir: filepath.Join(data, "plans")}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	l, cloned, err := c.CloneRepo(ctx, "example.test/acme/api")
	want := filepath.Join(data, "repos", "example.test", "acme", "api")
	if real, err := filepath.EvalSymlinks(want); err == nil {
		want = real // macOS: the temp dir is under /var, a link to /private/var
	}
	if err != nil || !cloned || l.Path != want {
		t.Fatalf("clone: %+v %v %v", l, cloned, err)
	}
	if _, err := os.Stat(filepath.Join(want, ".git")); err != nil {
		t.Fatal("not cloned")
	}
	res, err := c.Repos(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range res.Repos {
		found = found || r.Path == want
	}
	if !found {
		t.Fatalf("the clone is not in the repository list: %+v", res.Repos)
	}
	if _, cloned, err := c.CloneRepo(ctx, "https://example.test/acme/api.git"); err != nil || cloned {
		t.Fatalf("second clone: cloned=%v err=%v", cloned, err)
	}
	if _, _, err := c.CloneRepo(ctx, "file:///etc"); err == nil {
		t.Fatal("a local path was cloned")
	}
}

// Pictures added to Plan with Core's notes reach the planner in its folder.
func TestPlanPictures(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-pics-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &daemon.Server{Log: log, Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log, PlanDir: filepath.Join(data, "plans")}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	png := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	var up struct{ Name string }
	if err := postJSON(ts.URL+"/api/v1/images", `{"data":"`+png+`"}`, &up); err != nil || up.Name == "" {
		t.Fatalf("upload: %v %+v", err, up)
	}
	if resp, err := http.Get(ts.URL + "/api/v1/images/" + up.Name); err != nil || resp.StatusCode != 200 {
		t.Fatalf("preview: %v", err)
	}
	if err := postJSON(ts.URL+"/api/v1/images", `{"data":"aGVsbG8="}`, &up); err == nil {
		t.Fatal("not a picture: should be refused")
	}
	repo := gitRepo(t)
	if err := postJSON(ts.URL+"/api/v1/plans", `{"repo":"`+repo+`","prompt":"x","images":["../../etc/passwd"]}`, nil); err == nil {
		t.Fatal("a bad picture name must be refused")
	}
	var p domain.Plan
	if err := postJSON(ts.URL+"/api/v1/plans", `{"repo":"`+repo+`","prompt":"Match the mock-up","images":["`+up.Name+`"]}`, &p); err != nil {
		t.Fatal(err)
	}
	core, _ := st.Get(ctx, p.Core)
	want := filepath.Join(core.Worktree, ".orbyte/images", up.Name)
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("picture not in the planner's folder: %v", err)
	}
	if !strings.Contains(core.Prompt, want) || !strings.Contains(core.Prompt, "Pictures attached") {
		t.Fatalf("prompt does not name the picture: %s", core.Prompt)
	}
}

func postJSON(url, body string, out any) error {
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%d: %s", resp.StatusCode, b)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}
