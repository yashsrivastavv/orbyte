package daemon

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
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
	if c.Status != "In review" || len(c.History) != 3 || c.Summary != "Rounded refunds" {
		t.Fatalf("card %+v", c)
	}
	rows := map[string]jira.CardRow{}
	for _, r := range c.Rows {
		rows[r.Label] = r
	}
	if rows["Merge request"].Text != "!482 Round refunds" || rows["Merge request"].URL == "" || rows["Changes"].Text != "1 commits · 1 files · +9 −0" {
		t.Fatalf("rows %+v", c.Rows)
	}
	// The card survives a restart (state on disk), and a deleted card is posted again.
	s2 := &Server{Log: s.Log, Tracker: tr, JiraSyncPath: s.JiraSyncPath}
	tr.gone = true
	s2.updateCard(ctx, x.Mission, "Merged", func(c *cardState) { c.Status = "Merged" })
	if tr.posts != 2 || tr.last.Status != "Merged" || len(tr.last.History) != 4 {
		t.Fatalf("after delete: posts=%d card=%+v", tr.posts, tr.last)
	}
}
