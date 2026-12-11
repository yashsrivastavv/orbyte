package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/tracker/jira"
)

// Orbyte keeps one comment per Jira ticket, a card it edits as the work
// moves on (started, plan approved, sign-off, PR, merged), instead of a new
// comment for each step. If someone deletes the card, the next step posts a
// new one.

type cardState struct {
	CommentID string   `json:"commentId,omitempty"`
	Status    string   `json:"status,omitempty"`
	Agent     string   `json:"agent,omitempty"`
	Branch    string   `json:"branch,omitempty"`
	PRText    string   `json:"prText,omitempty"`
	PRURL     string   `json:"prUrl,omitempty"`
	Changes   string   `json:"changes,omitempty"`
	Summary   string   `json:"summary,omitempty"`
	SummaryAt string   `json:"summaryAt,omitempty"`
	Updated   string   `json:"updated,omitempty"`
	Plan      []string `json:"plan,omitempty"`
	PlanSum   string   `json:"planSum,omitempty"`
	History   []string `json:"history,omitempty"`
}

type jiraCards struct {
	mu  sync.Mutex
	mem map[string]*cardState // when there is no state file
}

// cardPoster is a tracker that can edit its comments (Jira).
type cardPoster interface {
	PostCard(ctx context.Context, key string, c jira.Card) (string, error)
	EditCard(ctx context.Context, key, id string, c jira.Card) error
}

// card is what Jira shows: a short summary of the change, nothing more.
// The plan, branch and history stay in Orbyte, where they are complete.
func (c *cardState) card() jira.Card {
	out := jira.Card{Status: c.Status, Summary: shortSummary(c.Summary), Updated: c.Updated}
	if out.Summary != "" && c.SummaryAt != "" {
		out.SummaryNote = "written by " + firstWord(c.Agent) + " at sign-off, " + c.SummaryAt
	}
	add := func(label, text, url string) {
		if text != "" {
			out.Rows = append(out.Rows, jira.CardRow{Label: label, Text: text, URL: url})
		}
	}
	label := "Pull request"
	if len(c.PRText) > 0 && c.PRText[0] == '!' {
		label = "Merge request"
	}
	add(label, c.PRText, c.PRURL)
	add("Changes", c.Changes, "")
	add("Agent", c.Agent, "")
	return out
}

func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return "the agent"
}

var listItem = regexp.MustCompile(`^(?:[-*•]|\d+[.)])\s+(.*)$`)

// shortSummary is the first few sentences of the agent's summary, at most
// about 320 characters and always ending at a sentence, without markdown
// lists, headings or code: Jira gets the gist, never a cut-off wall of text.
func shortSummary(s string) string {
	// First paragraph of prose; if the summary is only a list, its first items.
	var prose, items []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(prose) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "|") {
			continue
		}
		md := strings.NewReplacer("**", "", "`", "")
		if m := listItem.FindStringSubmatch(line); m != nil {
			if len(items) < 4 {
				items = append(items, strings.TrimRight(md.Replace(m[1]), ".;"))
			}
			continue
		}
		prose = append(prose, md.Replace(strings.TrimLeft(line, "> ")))
	}
	text := strings.Join(prose, " ")
	if text == "" && len(items) > 0 {
		text = strings.Join(items, "; ") + "."
	}
	const max = 320
	if len([]rune(text)) <= max {
		return text
	}
	r := []rune(text)[:max]
	cut := string(r)
	if i := strings.LastIndexAny(cut, ".!?"); i > 80 {
		return cut[:i+1]
	}
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return cut + "…"
}

func (s *Server) cardsPath() string {
	if s.JiraSyncPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.JiraSyncPath), "jira-cards.json")
}

func (s *Server) loadCards() map[string]*cardState {
	p := s.cardsPath()
	if p == "" {
		if s.cards.mem == nil {
			s.cards.mem = map[string]*cardState{}
		}
		return s.cards.mem
	}
	all := map[string]*cardState{}
	raw, err := os.ReadFile(p)
	if err == nil {
		_ = json.Unmarshal(raw, &all)
	} else if !errors.Is(err, os.ErrNotExist) {
		s.Log.Warn("jira card: read state", "err", err)
	}
	return all
}

func (s *Server) saveCards(all map[string]*cardState) {
	p := s.cardsPath()
	if p == "" {
		return
	}
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, p)
	}
}

// updateCard changes a ticket's card, adds event to its history, and writes
// it to Jira: an edit of the existing comment, or a new one.
func (s *Server) updateCard(ctx context.Context, key, event string, change func(c *cardState)) {
	if s.Tracker == nil || !isJiraKey(key) {
		return
	}
	s.cards.mu.Lock()
	defer s.cards.mu.Unlock()
	all := s.loadCards()
	c := all[key]
	if c == nil {
		c = &cardState{}
		all[key] = c
	}
	change(c)
	c.Updated = time.Now().Format("2 Jan 15:04")
	if event != "" {
		c.History = append(c.History, time.Now().Format("2 Jan 15:04")+" · "+event)
		if len(c.History) > 20 {
			c.History = c.History[len(c.History)-20:]
		}
	}
	card := c.card()
	defer s.saveCards(all)
	p, ok := s.Tracker.(cardPoster)
	if !ok {
		if err := s.Tracker.Comment(ctx, key, card.Text()); err != nil {
			s.Log.Warn("jira comment", "issue", key, "err", err)
		}
		return
	}
	if c.CommentID != "" {
		err := p.EditCard(ctx, key, c.CommentID, card)
		if err == nil {
			return
		}
		if !jira.NotFound(err) {
			s.Log.Warn("jira card: edit", "issue", key, "err", err)
			return
		}
		c.CommentID = "" // deleted: post a new one
	}
	id, err := p.PostCard(ctx, key, card)
	if err != nil {
		s.Log.Warn("jira card: post", "issue", key, "err", err)
		return
	}
	c.CommentID = id
}

// prRef is "!482" for a GitLab MR, "#12" for a GitHub PR.
func prRef(pr domain.PullRequest) string {
	if pr.Provider == "gitlab" {
		return fmt.Sprintf("!%d", pr.Number)
	}
	return fmt.Sprintf("#%d", pr.Number)
}

func prText(pr domain.PullRequest) string { return strings.TrimSpace(prRef(pr) + " " + pr.Title) }
