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
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// With live updates on, Core is told about the crew as things happen.
func TestResidentCoreWatchesTheCrew(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-core-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	lc := lifecycle.Manager{Store: st}
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), CoreLive: true, CoreBatch: time.Nanosecond, Sessions: session.Manager{Store: st, Lifecycle: lc,
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt, MaxLive: 1,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	if _, err := c.Core(ctx); err == nil {
		t.Fatal("no Core yet")
	}
	core, err := c.StartCore(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if !core.Resident || core.Name != "Core" || core.Role != domain.RoleCore || !strings.Contains(core.Prompt, "orbyte peek <name>") {
		t.Fatalf("core %+v", core.Session)
	}
	if _, err := os.Stat(filepath.Join(data, "wt", "_core", claudecode.SettingsFile)); err != nil {
		t.Fatal("Core needs hooks in its folder")
	}
	if again, _ := c.StartCore(ctx, false); again.ID != core.ID {
		t.Fatal("starting Core twice returns the same Core")
	}
	lc.ApplyActivity(ctx, core.ID, domain.ActivityIdle) // Core is ready

	// Core does not count toward the cap of 1 worker.
	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "fix it", Mission: "PAY-9"})
	if err != nil {
		t.Fatalf("worker should start despite Core running with cap 1: %v", err)
	}
	srv.Reap(ctx) // first look
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityActive)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityBlocked)
	srv.Reap(ctx)
	screen := waitScreen(t, rt, core.Runtime, "waiting for input")
	if !strings.Contains(screen, "Orbyte update:") || !strings.Contains(screen, "Forge (Dev, PAY-9) is waiting for input") {
		t.Fatalf("Core did not get the update:\n%s", screen)
	}

	// While Core itself waits on the user, updates are held, then delivered.
	lc.ApplyActivity(ctx, core.ID, domain.ActivityWaiting)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityActive)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityIdle)
	srv.Reap(ctx)
	if s, _ := rt.Capture(ctx, core.Runtime); strings.Contains(s, "finished its turn") {
		t.Fatal("update typed into Core while it was waiting on the user")
	}
	lc.ApplyActivity(ctx, core.ID, domain.ActivityIdle)
	srv.Reap(ctx)
	waitScreen(t, rt, core.Runtime, "Forge (Dev, PAY-9) finished its turn")

	// Routine updates gather for the batch; one that needs someone goes at
	// once, and takes the gathered ones with it.
	srv.CoreBatch = time.Hour
	before, _ := rt.Capture(ctx, core.Runtime)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityActive)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityIdle) // routine: a finished turn
	srv.Reap(ctx)
	time.Sleep(300 * time.Millisecond)
	if after, _ := rt.Capture(ctx, core.Runtime); strings.Count(after, "Orbyte update:") != strings.Count(before, "Orbyte update:") {
		t.Fatal("a routine update did not wait for the batch")
	}
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityActive)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityBlocked) // needs someone
	srv.Reap(ctx)
	screen = waitScreen(t, rt, core.Runtime, "finished its turn and is idle. Check with: orbyte peek Forge\n- Forge (Dev, PAY-9) is waiting")
	_ = screen
}

func waitScreen(t *testing.T, rt tmux.Runtime, name, want string) string {
	t.Helper()
	var s string
	for i := 0; i < 60; i++ {
		s, _ = rt.Capture(context.Background(), name)
		if strings.Contains(s, want) {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("screen never showed %q:\n%s", want, s)
	return s
}

// A new Core picks up the last Core's conversation, unless asked for a fresh one.
func TestCoreResumesItsConversation(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-core-r-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}

	tr := filepath.Join(data, "5f1c2a90-aaaa-bbbb-cccc-0123456789ab.jsonl")
	os.WriteFile(tr, []byte("{}\n"), 0o600)
	old := domain.Session{ID: "c-old", Name: "Core", Role: domain.RoleCore, Resident: true, Terminated: true,
		Transcript: tr, CreatedAt: time.Now().Add(-time.Hour)}
	if err := st.Create(ctx, old); err != nil {
		t.Fatal(err)
	}
	core, err := c.StartCore(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if core.Transcript != tr || !strings.Contains(core.Events[0].Text, "earlier conversation") {
		t.Fatalf("Core did not resume: %+v", core.Session)
	}
	if _, err := c.Kill(ctx, string(core.ID), false); err != nil {
		t.Fatal(err)
	}
	fresh, err := c.StartCore(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Transcript != "" || strings.Contains(fresh.Events[0].Text, "earlier") {
		t.Fatalf("--fresh resumed anyway: %+v", fresh.Session)
	}
}

// By default nothing is typed into Core's chat on its own: what changed in
// the crew goes along with your next message to Core, once.
func TestCoreGetsCrewUpdatesWithYourMessage(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	t.Setenv("ORBYTE_AGENT_NAME", "")
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-digest-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	lc := lifecycle.Manager{Store: st}
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: session.Manager{Store: st, Lifecycle: lc,
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	core, err := c.StartCore(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	lc.ApplyActivity(ctx, core.ID, domain.ActivityIdle)
	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "fix it", Mission: "PAY-9"})
	if err != nil {
		t.Fatal(err)
	}
	srv.Reap(ctx)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityActive)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityBlocked)
	srv.Reap(ctx)
	time.Sleep(300 * time.Millisecond)
	if screen, _ := rt.Capture(ctx, core.Runtime); strings.Contains(screen, "Forge") {
		t.Fatalf("an update was typed into Core's chat on its own:\n%s", screen)
	}

	// A slash command goes as typed: updates in front would make Claude Code
	// read it as an ordinary message. They wait for your next message.
	if _, err := c.Send(ctx, "Core", "/compact"); err != nil {
		t.Fatal(err)
	}
	if screen := waitScreen(t, rt, core.Runtime, "/compact"); strings.Contains(screen, "<crew-updates>") {
		t.Fatalf("updates were put in front of a slash command:\n%s", screen)
	}

	// Your message carries what changed, once.
	if _, err := c.Send(ctx, "Core", "how is it going?"); err != nil {
		t.Fatal(err)
	}
	screen := waitScreen(t, rt, core.Runtime, "how is it going?")
	if !strings.Contains(screen, "<crew-updates>") || !strings.Contains(screen, "Forge (Dev, PAY-9) is waiting for input") {
		t.Fatalf("updates not sent with the message:\n%s", screen)
	}
	once := strings.Count(screen, "<crew-updates>") // the stand-in echoes what it is sent
	got, _ := c.Get(ctx, "Core")
	if last := got.Events[len(got.Events)-1]; last.From != "You" || last.Text != "how is it going?" {
		t.Fatalf("history should hold only your words: %+v", last)
	}
	if _, err := c.Send(ctx, "Core", "and now?"); err != nil {
		t.Fatal(err)
	}
	screen = waitScreen(t, rt, core.Runtime, "and now?")
	if strings.Count(screen, "<crew-updates>") != once {
		t.Fatalf("updates were sent twice:\n%s", screen)
	}

	// Messages from agents to Core, and to other agents, go as they are.
	t.Setenv("ORBYTE_AGENT_NAME", "Forge")
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityIdle)
	srv.Reap(ctx)
	if _, err := c.Send(ctx, "Core", "done with PAY-9"); err != nil {
		t.Fatal(err)
	}
	screen = waitScreen(t, rt, core.Runtime, "done with PAY-9")
	if strings.Count(screen, "<crew-updates>") != once {
		t.Fatalf("an agent's message carried updates:\n%s", screen)
	}
}

func TestSplitCrewUpdates(t *testing.T) {
	up, rest := daemon.SplitCrewUpdates("<crew-updates>\n- Forge (Dev) is waiting for input.\n- Lens finished its turn.\n</crew-updates>\n\nhow is it going?")
	if len(up) != 2 || up[1] != "Lens finished its turn." || rest != "how is it going?" {
		t.Fatalf("%q %q", up, rest)
	}
	up, rest = daemon.SplitCrewUpdates("Orbyte update:\n- Forge (Dev) received 4 new review comment(s) on PR #1.")
	if len(up) != 1 || rest != "" {
		t.Fatalf("live update %q %q", up, rest)
	}
	if up, rest = daemon.SplitCrewUpdates("just a message"); up != nil || rest != "just a message" {
		t.Fatalf("plain %q %q", up, rest)
	}
}

// After a Dev pushes fixes and finishes its turn, its PR goes back to its
// Review agent for another look, once per new commit.
func TestReReviewAfterNewCommits(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-rerev-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	lc := lifecycle.Manager{Store: st}
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: session.Manager{Store: st, Lifecycle: lc,
		Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
		Agent: claudecode.Adapter{Command: []string{"sh", "-c", "cat"}}, OrbyteBin: "/x/orbyte"}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	pr := domain.PullRequest{Provider: "github", Number: 1, URL: "https://gh/x/pull/1", State: domain.PROpen, HeadSHA: "aaaaaaa1"}
	lc.ApplyPR(ctx, forge.ID, pr)
	lens, err := c.Review(ctx, string(forge.ID), "", "")
	if err != nil {
		t.Fatal(err)
	}
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityIdle)
	lc.ApplyActivity(ctx, lens.ID, domain.ActivityIdle)
	srv.Reap(ctx) // first look: the reviewer sees aaaaaaa1
	if s, _ := c.Get(ctx, string(forge.ID)); s.ReviewedHead != "aaaaaaa1" {
		t.Fatalf("reviewed head %q", s.ReviewedHead)
	}

	// Forge pushes fixes while working: nothing until it finishes its turn.
	pr.HeadSHA = "bbbbbbb2"
	lc.ApplyPR(ctx, forge.ID, pr)
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityActive)
	srv.Reap(ctx)
	if s, _ := c.Get(ctx, string(forge.ID)); s.ReviewedHead != "aaaaaaa1" {
		t.Fatal("asked for a re-review while Forge was still working")
	}
	lc.ApplyActivity(ctx, forge.ID, domain.ActivityIdle)
	srv.Reap(ctx)
	screen := waitScreen(t, rt, lens.Runtime, "now at bbbbbbb")
	if !strings.Contains(screen, "Look at Forge's work again") {
		t.Fatalf("Lens was not asked to look again:\n%s", screen)
	}
	if s, _ := c.Get(ctx, string(forge.ID)); s.ReviewedHead != "bbbbbbb2" {
		t.Fatalf("reviewed head after re-review %q", s.ReviewedHead)
	}
	time.Sleep(200 * time.Millisecond)
	screen, _ = rt.Capture(ctx, lens.Runtime)
	asks := strings.Count(screen, "Look at Forge's work again") // the stand-in echoes what it is sent
	srv.Reap(ctx)
	time.Sleep(200 * time.Millisecond)
	if screen, _ := rt.Capture(ctx, lens.Runtime); strings.Count(screen, "Look at Forge's work again") != asks {
		t.Fatalf("asked twice for one push:\n%s", screen)
	}
}
