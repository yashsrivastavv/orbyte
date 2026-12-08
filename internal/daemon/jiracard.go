package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

func (c *cardState) card() jira.Card {
	out := jira.Card{Status: c.Status, Summary: clip(c.Summary, 700), Plan: c.Plan, PlanSum: clip(c.PlanSum, 200), History: c.History}
	add := func(label, text, url string) {
		if text != "" {
			out.Rows = append(out.Rows, jira.CardRow{Label: label, Text: text, URL: url})
		}
	}
	add("Agent", c.Agent, "")
	add("Branch", c.Branch, "")
	label := "Pull request"
	if len(c.PRText) > 0 && c.PRText[0] == '!' {
		label = "Merge request"
	}
	add(label, c.PRText, c.PRURL)
	add("Changes", c.Changes, "")
	return out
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
