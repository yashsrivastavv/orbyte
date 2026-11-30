package domain

import (
	"fmt"
	"strings"
	"time"
)

// Issue is a ticket from the tracker (Jira), normalized for ORBYTE.
type Issue struct {
	Key         string   `json:"key"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"` // plain text
	Status      string   `json:"status"`
	StatusGroup string   `json:"statusGroup"` // new | indeterminate | done
	Type        string   `json:"type"`
	Priority    string   `json:"priority"`
	Labels      []string `json:"labels"`
	URL         string   `json:"url"`
}

// TaskPrompt turns a ticket into the first message a crew member receives.
// extra is optional guidance from the user.
func (i Issue) TaskPrompt(extra string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Jira ticket %s: %s\n", i.Key, i.Summary)
	if i.URL != "" {
		fmt.Fprintf(&b, "Link: %s\n", i.URL)
	}
	if d := strings.TrimSpace(i.Description); d != "" {
		const max = 6000
		if len(d) > max {
			d = d[:max] + "\n[description truncated]"
		}
		fmt.Fprintf(&b, "\nDescription:\n%s\n", d)
	}
	if e := strings.TrimSpace(extra); e != "" {
		fmt.Fprintf(&b, "\nAdditional instructions:\n%s\n", e)
	}
	return strings.TrimSpace(b.String())
}

// IssueComment is a comment on a ticket.
type IssueComment struct {
	ID     string    `json:"id"`
	Author string    `json:"author"`
	Text   string    `json:"text"` // plain text
	At     time.Time `json:"at"`
}

// FromORBYTE reports whether ORBYTE wrote the comment: every comment it
// posts starts with "ORBYTE".
func (c IssueComment) FromORBYTE() bool {
	return strings.HasPrefix(strings.TrimSpace(c.Text), "ORBYTE")
}
