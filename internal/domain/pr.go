package domain

import (
	"fmt"
	"regexp"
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
	Provider   string    `json:"provider"` // github | gitlab
	Number     int       `json:"number"`   // PR number or MR iid
	URL        string    `json:"url"`
	Title      string    `json:"title"`
	State      PRState   `json:"state"`
	Draft      bool      `json:"draft"`
	HeadSHA    string    `json:"headSha"`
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
	// Thread is the GitLab discussion a note belongs to, for replies.
	Thread string `json:"thread,omitempty"`
}

// ReplyMarker is hidden in every reply ORBYTE posts, so a reply is never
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
	SentAt    time.Time  `json:"sentAt,omitempty"`
	SentTurn  int        `json:"sentTurn"`
	Reminded  bool       `json:"reminded,omitempty"`
	RepliedAt *time.Time `json:"repliedAt,omitempty"`
	Reply     string     `json:"reply,omitempty"`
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

// From names who wrote a comment: the agent that posted it through ORBYTE
// (signed "<sub>Lens (Review agent) via ORBYTE</sub>"), otherwise the author.
func (c ReviewComment) From() string {
	const open, close = "<sub>", " via ORBYTE</sub>"
	if j := strings.LastIndex(c.Body, close); j > 0 {
		if i := strings.LastIndex(c.Body[:j], open); i >= 0 {
			return c.Body[i+len(open) : j]
		}
	}
	return c.Author
}

// Text is the comment without ORBYTE's signature and hidden markers.
func (c ReviewComment) Text() string {
	b := c.Body
	if j := strings.LastIndex(b, " via ORBYTE</sub>"); j > 0 {
		if i := strings.LastIndex(b[:j], "<sub>"); i >= 0 {
			b = b[:i] + b[j+len(" via ORBYTE</sub>"):]
		}
	}
	for _, m := range []string{ReplyMarker, SummaryMarker} {
		b = strings.ReplaceAll(b, m, "")
	}
	return strings.TrimSpace(b)
}

var commentRefPatterns = []struct {
	re     *regexp.Regexp
	prefix string
}{
	{regexp.MustCompile(`#discussion_r(\d+)`), "comment-"},
	{regexp.MustCompile(`#issuecomment-(\d+)`), "issuecomment-"},
	{regexp.MustCompile(`#pullrequestreview-(\d+)`), "review-"},
	{regexp.MustCompile(`#note_(\d+)`), "note-"},
}

// MatchComment finds the comment a person or agent meant: its id as ORBYTE
// shows it ("comment-123", "[comment-123]"), the bare number ("123",
// "#123"), or the comment's link on GitHub or GitLab.
func MatchComment(cs []ReviewComment, ref string) (ReviewComment, bool) {
	ref = strings.TrimSpace(ref)
	for _, p := range commentRefPatterns {
		if m := p.re.FindStringSubmatch(ref); m != nil {
			ref = p.prefix + m[1]
			break
		}
	}
	ref = strings.Trim(ref, "[]#() ")
	for _, c := range cs {
		if c.ID == ref {
			return c, true
		}
	}
	if ref == "" || strings.Trim(ref, "0123456789") != "" {
		return ReviewComment{}, false
	}
	for _, c := range cs {
		if i := strings.LastIndexByte(c.ID, '-'); i >= 0 && c.ID[i+1:] == ref {
			return c, true
		}
	}
	return ReviewComment{}, false
}
