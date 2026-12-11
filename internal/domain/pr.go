package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// PRState is the pull/merge request lifecycle state.
type PRState string

const (
	PROpen   PRState = "open"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed"
)

// CIState summarizes all checks on the PR's head commit.
type CIState string

const (
	CINone    CIState = "none"
	CIPending CIState = "pending"
	CIPassing CIState = "passing"
	CIFailing CIState = "failing"
)

// Check is one CI job or check run.
type Check struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"` // provider status, e.g. failed, success, running
	Failed  bool   `json:"failed"`
	URL     string `json:"url,omitempty"`
	LogTail string `json:"logTail,omitempty"` // filled only when a nudge is prepared
}

// PullRequest is the durable PR/MR fact a session owns. "PR" covers GitLab MRs too.
type PullRequest struct {
	// Author is who opened it; agents post with this account.
	Author   string  `json:"author,omitempty"`
	Provider string  `json:"provider"` // github | gitlab
	Number   int     `json:"number"`   // PR number or MR iid
	URL      string  `json:"url"`
	Title    string  `json:"title"`
	State    PRState `json:"state"`
	Draft    bool    `json:"draft"`
	HeadSHA  string  `json:"headSha"`
	// HeadBranch is the PR's source branch; Fork means it lives in another
	// repository (a fork), so pushing to it from here is not possible.
	HeadBranch string `json:"headBranch,omitempty"`
	Fork       bool   `json:"fork,omitempty"`
	// BaseBranch is the branch the PR merges into (GitLab: target branch).
	BaseBranch string    `json:"baseBranch,omitempty"`
	CI         CIState   `json:"ci"`
	Conflict   bool      `json:"conflict"` // cannot merge cleanly into the base branch
	Checks     []Check   `json:"checks,omitempty"`
	ObservedAt time.Time `json:"observedAt"`
}

// FailedChecks returns the checks that failed, sorted by name.
func (p PullRequest) FailedChecks() []Check {
	var out []Check
	for _, c := range p.Checks {
		if c.Failed {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// CIFailureSignature identifies one failing state: the same failures on the
// same commit produce the same signature, so the agent is nudged once.
func (p PullRequest) CIFailureSignature() string {
	if p.CI != CIFailing {
		return ""
	}
	parts := []string{p.HeadSHA}
	for _, c := range p.FailedChecks() {
		parts = append(parts, c.ID+":"+c.Name)
	}
	return strings.Join(parts, "|")
}

// ReviewComment is a review remark on a PR/MR that the owning agent should address.
type ReviewComment struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	Body   string `json:"body"`
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	URL    string `json:"url,omitempty"`
	// Thread is the review thread (GitHub) or discussion (GitLab) it is in.
	Thread string `json:"thread,omitempty"`
	// InReply is true for a reply inside a thread, false for the comment
	// that started it.
	InReply bool `json:"inReply,omitempty"`
}

// ReplyMarker is hidden in every reply Orbyte posts, so a reply is never
// forwarded back to the agent as a new comment.
const ReplyMarker = "<!-- orbyte-reply -->"

// SummaryMarker is hidden in a reviewer's closing summary on the PR. The
// summary goes to the Dev agent directly, so it is not forwarded again.
const SummaryMarker = "<!-- orbyte-summary -->"

// Forwardable reports whether a comment body should reach the agent.
func Forwardable(body string) bool {
	return strings.TrimSpace(body) != "" && !strings.Contains(body, ReplyMarker) && !strings.Contains(body, SummaryMarker)
}

// PRComment follows one comment on the agent's PR/MR.
type PRComment struct {
	ReviewComment
	SentAt   time.Time `json:"sentAt,omitempty"`
	SentTurn int       `json:"sentTurn"`
}

// Where is "path:line", "path", or "" for a comment on the whole PR.
func (c ReviewComment) Where() string {
	if c.Path == "" {
		return ""
	}
	if c.Line > 0 {
		return fmt.Sprintf("%s:%d", c.Path, c.Line)
	}
	return c.Path
}

// MaxTrackedComments bounds the comments kept per session.
const MaxTrackedComments = 60

// From names who wrote a comment: the agent that posted it through Orbyte
// (signed "<sub>Lens (Review agent) via Orbyte</sub>"), otherwise the author.
func (c ReviewComment) From() string {
	const open, close = "<sub>", " via Orbyte</sub>"
	if j := strings.LastIndex(c.Body, close); j > 0 {
		if i := strings.LastIndex(c.Body[:j], open); i >= 0 {
			return c.Body[i+len(open) : j]
		}
	}
	return c.Author
}

// Text is the comment without Orbyte's signature and hidden markers.
func (c ReviewComment) Text() string {
	b := c.Body
	if j := strings.LastIndex(b, " via Orbyte</sub>"); j > 0 {
		if i := strings.LastIndex(b[:j], "<sub>"); i >= 0 {
			b = b[:i] + b[j+len(" via Orbyte</sub>"):]
		}
	}
	for _, m := range []string{ReplyMarker, SummaryMarker} {
		b = strings.ReplaceAll(b, m, "")
	}
	return strings.TrimSpace(b)
}

// WithoutAuthorReplies drops the PR author's replies inside threads, as
// agent-orchestrator does. Agents post with the author's account, so such a
// reply is the agent answering feedback, not feedback for it. A thread the
// author starts is kept: that is the author reviewing their own PR.
// AnsweredThreads are the open threads whose latest comment is a reply by
// author (the PR's author: the agent's account), among threads whose first
// comment's ID is in sent. cs is in the host's order, oldest first.
func AnsweredThreads(cs []ReviewComment, author string, sent map[string]bool) []string {
	author = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(author), "@"))
	if author == "" {
		return nil
	}
	last := map[string]ReviewComment{}
	ours := map[string]bool{}
	var order []string
	for _, c := range cs {
		if c.Thread == "" {
			continue
		}
		if _, seen := last[c.Thread]; !seen {
			order = append(order, c.Thread)
		}
		last[c.Thread] = c
		if sent[c.ID] {
			ours[c.Thread] = true
		}
	}
	var out []string
	for _, t := range order {
		c := last[t]
		if ours[t] && c.InReply && strings.EqualFold(strings.TrimPrefix(c.Author, "@"), author) {
			out = append(out, t)
		}
	}
	return out
}

func WithoutAuthorReplies(cs []ReviewComment, author string) []ReviewComment {
	author = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(author), "@"))
	if author == "" {
		return cs
	}
	out := make([]ReviewComment, 0, len(cs))
	for _, c := range cs {
		if c.InReply && strings.EqualFold(strings.TrimPrefix(c.Author, "@"), author) {
			continue
		}
		out = append(out, c)
	}
	return out
}
