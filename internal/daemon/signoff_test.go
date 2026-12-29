package daemon_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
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

func commit(t *testing.T, dir, file, body, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", file}, {"commit", "-q", "-m", msg}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

type signOffWorld struct {
	ctx context.Context
	st  store.Store
	rt  tmux.Runtime
	lc  lifecycle.Manager
	srv *daemon.Server
	c   client.Client
}

func newSignOffWorld(t *testing.T) signOffWorld {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-signoff-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	lc := lifecycle.Manager{Store: st}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &daemon.Server{Log: log, Sessions: session.Manager{Store: st, Lifecycle: lc, SignOffGate: true,
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	srv.Plans = &planner.Manager{Store: st, Sessions: srv.Sessions, Log: log, PlanDir: filepath.Join(data, "plans")}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return signOffWorld{context.Background(), st, rt, lc, srv, client.Client{Base: ts.URL, HTTP: ts.Client()}}
}

func (w signOffWorld) turn(id domain.SessionID) {
	w.lc.ApplyActivity(w.ctx, id, domain.ActivityActive)
	w.lc.ApplyActivity(w.ctx, id, domain.ActivityIdle)
	w.srv.Reap(w.ctx)
}

// A Dev that finishes with changes waits for your sign-off; you can send
// it back with notes, or approve and choose who checks it.
func TestSignOffBeforeQAAndReview(t *testing.T) {
	t.Setenv("ORBYTE_AGENT_NAME", "")
	w := newSignOffWorld(t)
	forge, err := w.c.Spawn(w.ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "add rate limits"})
	if err != nil {
		t.Fatal(err)
	}
	if forge.BaseCommit == "" {
		t.Fatal("the starting commit was not recorded")
	}
	w.turn(forge.ID) // a turn with nothing done: nothing to approve
	if x, _ := w.c.Get(w.ctx, string(forge.ID)); x.SignOff != nil {
		t.Fatal("asked to approve no changes")
	}

	commit(t, forge.Worktree, "limits.go", "package x\n\nconst Max = 10\n", "Add rate limits")
	commit(t, forge.Worktree, "limits_test.go", "package x\n", "Test rate limits")
	w.turn(forge.ID)
	x, _ := w.c.Get(w.ctx, string(forge.ID))
	if x.Status != domain.StatusSignOff || x.SignOff == nil || len(x.SignOff.Commits) != 2 || len(x.SignOff.Files) != 2 ||
		x.SignOff.Added != 4 || !strings.Contains(x.SignOff.Commits[0], "Test rate limits") {
		t.Fatalf("sign-off %s %+v", x.Status, x.SignOff)
	}
	if strings.Join(x.Checks, ",") != "qa,review" || x.InPlan != "" {
		t.Fatalf("defaults %v %q", x.Checks, x.InPlan)
	}

	// Ask for changes: the note reaches Forge and the summary goes away.
	if _, err := w.c.SignOff(w.ctx, string(forge.ID), daemon.SignOffRequest{Action: "changes"}); err == nil {
		t.Fatal("asking for changes needs a note")
	}
	if _, err := w.c.SignOff(w.ctx, string(forge.ID), daemon.SignOffRequest{Action: "changes", Note: "Make the limit configurable"}); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, w.rt, x.Runtime, "Make the limit configurable")
	if x, _ = w.c.Get(w.ctx, string(forge.ID)); x.SignOff != nil || x.Status == domain.StatusSignOff {
		t.Fatalf("still waiting after asking for changes: %s", x.Status)
	}

	// It works, commits, finishes: approve and send to Review only.
	commit(t, forge.Worktree, "limits.go", "package x\n\nvar Max = 10\n", "Make the limit configurable")
	w.turn(forge.ID)
	x, _ = w.c.Get(w.ctx, string(forge.ID))
	if x.SignOff == nil || len(x.SignOff.Commits) != 3 {
		t.Fatalf("second sign-off %+v", x.SignOff)
	}
	res, err := w.c.SignOff(w.ctx, string(forge.ID), daemon.SignOffRequest{Action: "approve", Send: []string{"review"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Started) != 1 || !strings.Contains(res.Started[0], "(Review) started") || res.Session.ApprovedHead != x.SignOff.Head ||
		res.Session.SignOff != nil {
		t.Fatalf("approve %+v", res)
	}
	if _, err := w.c.SignOff(w.ctx, string(forge.ID), daemon.SignOffRequest{Action: "approve"}); err == nil {
		t.Fatal("approved twice")
	}
	w.srv.Reap(w.ctx)
	if x, _ = w.c.Get(w.ctx, string(forge.ID)); x.SignOff != nil {
		t.Fatal("approved work asked for sign-off again")
	}

	// Fixes after review: approve again, and the same reviewer looks again.
	commit(t, forge.Worktree, "limits.go", "package x\n\nvar Max = 20\n", "Raise the limit")
	w.turn(forge.ID)
	res, err = w.c.SignOff(w.ctx, string(forge.ID), daemon.SignOffRequest{Action: "approve", Send: []string{"review"}})
	if err != nil || len(res.Started) != 1 || !strings.Contains(res.Started[0], "asked to look again") {
		t.Fatalf("second approve %v %+v", err, res)
	}
}

// The agent goes back to work (a CI failure) while you read its changes: the
// answer still counts for the commit you looked at, and for no other.
func TestSignOffWhileWorkingAgain(t *testing.T) {
	t.Setenv("ORBYTE_AGENT_NAME", "")
	w := newSignOffWorld(t)
	forge, err := w.c.Spawn(w.ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "add rate limits"})
	if err != nil {
		t.Fatal(err)
	}
	commit(t, forge.Worktree, "limits.go", "package x\n", "Add rate limits")
	w.turn(forge.ID)
	x, _ := w.c.Get(w.ctx, string(forge.ID))
	head := x.SignOff.Head
	busy := func() {
		if _, err := w.srv.Sessions.Lifecycle.ApplyHook(w.ctx, forge.ID, domain.ActivityActive, ""); err != nil {
			t.Fatal(err)
		}
	}
	busy()
	if x, _ = w.c.Get(w.ctx, string(forge.ID)); x.SignOff != nil || x.PastSignOff == nil {
		t.Fatalf("back at work: %+v %+v", x.SignOff, x.PastSignOff)
	}
	if _, err := w.c.SignOff(w.ctx, string(forge.ID), daemon.SignOffRequest{Action: "approve"}); err == nil {
		t.Fatal("approved without saying which changes")
	}
	res, err := w.c.SignOff(w.ctx, string(forge.ID), daemon.SignOffRequest{Action: "approve", Head: head})
	if err != nil || res.Session.ApprovedHead != head {
		t.Fatalf("approve %v %+v", err, res)
	}
	w.turn(forge.ID)
	if x, _ = w.c.Get(w.ctx, string(forge.ID)); x.SignOff != nil {
		t.Fatal("asked again about approved changes")
	}
	// A commit after the one you looked at is not approved with it.
	commit(t, forge.Worktree, "limits.go", "package x\n\nvar a int\n", "More")
	w.turn(forge.ID)
	x, _ = w.c.Get(w.ctx, string(forge.ID))
	head = x.SignOff.Head
	busy()
	commit(t, forge.Worktree, "limits.go", "package x\n\nvar b int\n", "Even more")
	if _, err := w.c.SignOff(w.ctx, string(forge.ID), daemon.SignOffRequest{Action: "approve", Head: head}); err == nil || !strings.Contains(err.Error(), "newer changes") {
		t.Fatalf("approved unseen changes: %v", err)
	}
}

// In a plan, QA starts only after you approve the Dev's work.
func TestPlanWaitsForSignOff(t *testing.T) {
	w := newSignOffWorld(t)
	p, err := w.c.StartPlan(w.ctx, gitRepo(t), "", "Rate limits", []string{"review"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.c.SubmitPlan(w.ctx, string(p.Core), `{"summary":"s","tasks":[{"id":"t1","role":"dev","title":"a","prompt":"b"},{"id":"t2","role":"qa","title":"c","prompt":"d","dependsOn":["t1"]}]}`); err != nil {
		t.Fatal(err)
	}
	p, err = w.c.PlanAction(w.ctx, p.Key, "approve", "")
	if err != nil {
		t.Fatal(err)
	}
	dev, _ := w.c.Get(w.ctx, string(p.Tasks[0].Session))
	commit(t, dev.Worktree, "a.go", "package a\n", "Do a")
	w.turn(dev.ID)
	if p, _ = w.c.Plan(w.ctx, p.Key); p.Tasks[0].Status != domain.TaskRunning || p.Tasks[1].Status != domain.TaskPending {
		t.Fatalf("QA started before sign-off: %+v", p.Tasks)
	}
	x, _ := w.c.Get(w.ctx, string(dev.ID))
	if x.SignOff == nil || x.InPlan != p.Key {
		t.Fatalf("sign-off in plan %+v %q", x.SignOff, x.InPlan)
	}
	res, err := w.c.SignOff(w.ctx, string(dev.ID), daemon.SignOffRequest{Action: "approve", Send: []string{"qa", "review"}})
	if err != nil || res.Plan != p.Key || len(res.Started) != 0 {
		t.Fatalf("approve in plan: %v %+v", err, res)
	}
	if p, _ = w.c.Plan(w.ctx, p.Key); p.Tasks[0].Status != domain.TaskDone || p.Tasks[1].Status != domain.TaskRunning {
		t.Fatalf("after sign-off %+v", p.Tasks)
	}
}
