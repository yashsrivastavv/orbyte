package daemon

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/tracker/jira"
)

type cardTracker struct {
	syncTracker
	posts, edits int
	gone         bool // the card was deleted in Jira
	last         jira.Card
}

func (c *cardTracker) PostCard(_ context.Context, _ string, card jira.Card) (string, error) {
	c.posts++
	c.gone = false
	c.last = card
	return "c" + itoa(c.posts), nil
}

func (c *cardTracker) EditCard(_ context.Context, _, _ string, card jira.Card) error {
	if c.gone {
		return &jira.APIError{Status: 404}
	}
	c.edits++
	c.last = card
	return nil
}

func itoa(n int) string { return string(rune('0' + n)) }

// Every step edits one Orbyte comment on the ticket; a deleted one is posted again.
func TestJiraCardIsOneCommentEditedInPlace(t *testing.T) {
	tr := &cardTracker{}
	dir := t.TempDir()
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Tracker: tr, JiraSyncPath: filepath.Join(dir, "jira-sync.json")}
	ctx := context.Background()
	x := domain.Session{Name: "Forge", Role: domain.RoleDev, Mission: "NCS-13664", Branch: "orbyte/abc"}
	s.updateCard(ctx, x.Mission, "Forge started", func(c *cardState) { c.Status, c.Agent, c.Branch = "In progress", "Forge (Dev agent)", x.Branch })
	s.jiraOnSignOff(ctx, x, &domain.SignOff{Summary: "Rounded refunds", Commits: []string{"a"}, Files: []domain.FileChange{{Path: "a.go"}}, Added: 9})
	s.AnnouncePR(ctx, x, domain.PullRequest{Provider: "gitlab", Number: 482, Title: "Round refunds", URL: "https://gitlab.x/a/b/-/merge_requests/482"})
	if tr.posts != 1 || tr.edits != 2 || len(tr.posted) != 0 {
		t.Fatalf("posts=%d edits=%d plain=%d", tr.posts, tr.edits, len(tr.posted))
	}
	c := tr.last
	// Only a summary of the change: no plan, branch or history on the card.
	if c.Status != "In review" || len(c.History) != 0 || len(c.Plan) != 0 || c.Summary != "Rounded refunds" ||
		!strings.Contains(c.SummaryNote, "Forge at sign-off") || c.Updated == "" {
		t.Fatalf("card %+v", c)
	}
	rows := map[string]jira.CardRow{}
	for _, r := range c.Rows {
		rows[r.Label] = r
	}
	if rows["Merge request"].Text != "!482 Round refunds" || rows["Merge request"].URL == "" || rows["Changes"].Text != "1 commit · 1 file · +9 −0" {
		t.Fatalf("rows %+v", c.Rows)
	}
	// The card survives a restart (state on disk), and a deleted card is posted again.
	s2 := &Server{Log: s.Log, Tracker: tr, JiraSyncPath: s.JiraSyncPath}
	tr.gone = true
	s2.updateCard(ctx, x.Mission, "Merged", func(c *cardState) { c.Status = "Merged" })
	if tr.posts != 2 || tr.last.Status != "Merged" || tr.last.Summary != "Rounded refunds" {
		t.Fatalf("after delete: posts=%d card=%+v", tr.posts, tr.last)
	}
}

func TestShortSummaryIsTheGist(t *testing.T) {
	long := "**Fixed** the rounding of multi-leg refunds: each leg is now rounded once, at the end. " +
		"Added `RefundLegTest` covering 2, 3 and 5 legs. The full suite passes locally. " +
		"I also looked at the payout path and it is not affected, because it never splits amounts across legs and so never hits this code.\n" +
		"- bullet that should not appear\n\n## Notes\nThe commit hasn't been pushed yet."
	got := shortSummary(long)
	if len(got) > 320 || strings.Contains(got, "**") || strings.Contains(got, "`") || strings.Contains(got, "pushed") || strings.Contains(got, "Notes") {
		t.Fatalf("summary %q", got)
	}
	if !strings.HasSuffix(got, ".") || !strings.HasPrefix(got, "Fixed the rounding") {
		t.Fatalf("not cut at a sentence: %q", got)
	}
	if shortSummary("Done.") != "Done." {
		t.Fatal("a short summary changed")
	}
	if got := shortSummary("- Fixed rounding\n- Added tests.\n- Updated docs"); got != "Fixed rounding; Added tests; Updated docs." {
		t.Fatalf("list-only summary: %q", got)
	}
}

// The MR targets release; the card's numbers count only the agent's own
// commits, and follow when it pushes more.
func TestCardChangesFollowTheTargetBranch(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	file := func(name, body string) {
		os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644)
		git("add", name)
	}
	git("init", "-q", "-b", "master")
	file("a", "a\n")
	git("commit", "-qm", "base")
	git("checkout", "-q", "-b", "release")
	for i := 0; i < 5; i++ {
		file("r"+itoa(i), "release\n")
		git("commit", "-qm", "release work")
	}
	git("checkout", "-q", "-b", "feature")
	file("f.go", "one\ntwo\n")
	git("commit", "-qm", "the change")

	tr := &cardTracker{}
	dir := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(dir, "s.json"))
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Tracker: tr, JiraSyncPath: filepath.Join(dir, "jira-sync.json"),
		Sessions: session.Manager{Store: st}}
	x := domain.Session{ID: "a", Name: "Forge", Role: domain.RoleDev, Mission: "NCS-1", Worktree: repo, RepoPath: repo,
		PR: &domain.PullRequest{Provider: "gitlab", Number: 7, State: domain.PROpen, BaseBranch: "release"}}
	s.updateCard(ctx, x.Mission, "", func(c *cardState) { c.Status = "In review" })
	s.refreshCardChanges(ctx, []domain.Session{x})
	if got := tr.last.Rows; len(got) == 0 || got[len(got)-1].Text != "1 commit · 1 file · +2 −0" {
		t.Fatalf("rows %+v", got)
	}
	edits := tr.edits
	s.refreshCardChanges(ctx, []domain.Session{x}) // nothing new: no edit
	if tr.edits != edits {
		t.Fatal("edited the card with the same numbers")
	}
	file("f_test.go", "t\n")
	git("commit", "-qm", "tests")
	s.refreshCardChanges(ctx, []domain.Session{x})
	if got := tr.last.Rows[len(tr.last.Rows)-1].Text; got != "2 commits · 2 files · +3 −0" {
		t.Fatalf("after a push: %q", got)
	}
}
