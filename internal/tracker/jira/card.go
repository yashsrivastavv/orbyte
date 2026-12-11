package jira

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Card is Orbyte's single comment on a ticket, edited as the work moves on
// instead of a new comment for every step.
type Card struct {
	Status      string    // "In progress", "In review", "Merged"
	Rows        []CardRow // Agent, Branch, Merge request, Changes
	Summary     string    // what the agent changed, in its words
	Plan        []string  // approved plan tasks
	PlanSum     string    // the plan in one line
	SummaryNote string    // who wrote the summary and when, shown under it
	Updated     string    // when Orbyte last changed the card
	History     []string  // newest last: "8 Dec 13:05 · Forge started"
}

// CardRow is one "Label: value" line; URL makes the value a link.
type CardRow struct {
	Label, Text, URL string
}

func txt(s string, marks ...map[string]any) map[string]any {
	n := map[string]any{"type": "text", "text": s}
	if len(marks) > 0 {
		m := make([]any, len(marks))
		for i := range marks {
			m[i] = marks[i]
		}
		n["marks"] = m
	}
	return n
}

var strong = map[string]any{"type": "strong"}

func link(href string) map[string]any {
	return map[string]any{"type": "link", "attrs": map[string]any{"href": href}}
}

func para(content ...any) map[string]any {
	return map[string]any{"type": "paragraph", "content": content}
}

func list(kind string, items []any) map[string]any {
	return map[string]any{"type": kind, "content": items}
}

func item(content ...any) map[string]any {
	return map[string]any{"type": "listItem", "content": []any{para(content...)}}
}

// lines turns text into paragraph content with line breaks.
func lines(s string) []any {
	var out []any
	for i, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if i > 0 {
			out = append(out, map[string]any{"type": "hardBreak"})
		}
		if l = strings.TrimRight(l, " "); l != "" {
			out = append(out, txt(l))
		}
	}
	return out
}

// ADF renders the card in Jira's document format. It starts with the word
// "Orbyte", which is how Orbyte knows its own comments when reading a ticket.
func (c Card) ADF() map[string]any { return c.adf(true) }

func (c Card) adf(expand bool) map[string]any {
	var doc []any
	head := []any{txt("Orbyte", strong)}
	if c.Status != "" {
		head = append(head, txt(" · "), txt(c.Status, strong))
	}
	doc = append(doc, para(head...))
	if len(c.Rows) > 0 {
		var items []any
		for _, r := range c.Rows {
			val := txt(r.Text)
			if r.URL != "" {
				val = txt(r.Text, link(r.URL))
			}
			items = append(items, item(txt(r.Label+": ", strong), val))
		}
		doc = append(doc, list("bulletList", items))
	}
	if s := strings.TrimSpace(c.Summary); s != "" {
		doc = append(doc, para(txt("Summary", strong)), para(lines(s)...))
		if c.SummaryNote != "" {
			doc = append(doc, para(txt(c.SummaryNote, map[string]any{"type": "em"})))
		}
	}
	if len(c.Plan) > 0 {
		var items []any
		for _, p := range c.Plan {
			items = append(items, item(txt(p)))
		}
		head := []any{txt("Plan", strong)}
		if c.PlanSum != "" {
			head = append(head, txt(": "+c.PlanSum))
		}
		doc = append(doc, para(head...), list("orderedList", items))
	}
	if c.Updated != "" {
		doc = append(doc, para(txt("Updated by Orbyte, "+c.Updated, map[string]any{"type": "em"})))
	}
	if len(c.History) > 0 {
		h := c.History
		if len(h) > 6 {
			h = h[len(h)-6:]
		}
		if expand { // collapsed, so the card stays short
			doc = append(doc, map[string]any{"type": "expand", "attrs": map[string]any{"title": "History"},
				"content": []any{para(lines(strings.Join(h, "\n"))...)}})
		} else {
			doc = append(doc, para(txt("History", strong)), para(lines(strings.Join(h, "\n"))...))
		}
	}
	return map[string]any{"type": "doc", "version": 1, "content": doc}
}

// Text is the card as plain text, for trackers without rich comments.
func (c Card) Text() string {
	var b strings.Builder
	b.WriteString("Orbyte")
	if c.Status != "" {
		b.WriteString(" · " + c.Status)
	}
	for _, r := range c.Rows {
		b.WriteString("\n- " + r.Label + ": " + r.Text)
		if r.URL != "" && r.URL != r.Text {
			b.WriteString(" (" + r.URL + ")")
		}
	}
	if s := strings.TrimSpace(c.Summary); s != "" {
		b.WriteString("\n\nSummary:\n" + s)
	}
	for i, p := range c.Plan {
		if i == 0 {
			b.WriteString("\n\nPlan:")
			if c.PlanSum != "" {
				b.WriteString(" " + c.PlanSum)
			}
		}
		fmt.Fprintf(&b, "\n%d. %s", i+1, p)
	}
	return b.String()
}

// PostCard adds the card as a new comment and returns its id.
func (c *Client) PostCard(ctx context.Context, key string, card Card) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	path := "/rest/api/3/issue/" + url.PathEscape(key) + "/comment"
	err := c.do(ctx, "POST", path, map[string]any{"body": card.adf(true)}, &out)
	if refused(err) && len(card.History) > 0 {
		// Some sites refuse collapsible sections in comments.
		err = c.do(ctx, "POST", path, map[string]any{"body": card.adf(false)}, &out)
	}
	return out.ID, err
}

// EditCard replaces the comment id with the card.
func (c *Client) EditCard(ctx context.Context, key, id string, card Card) error {
	path := "/rest/api/3/issue/" + url.PathEscape(key) + "/comment/" + url.PathEscape(id)
	err := c.do(ctx, "PUT", path, map[string]any{"body": card.adf(true)}, nil)
	if refused(err) && len(card.History) > 0 {
		err = c.do(ctx, "PUT", path, map[string]any{"body": card.adf(false)}, nil)
	}
	return err
}

// refused reports a 400: Jira did not accept the comment's content.
func refused(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 400
}

// NotFound reports a 404, such as a comment someone deleted.
func NotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 404
}
