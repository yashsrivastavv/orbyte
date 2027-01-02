// Package domain holds Orbyte's shared vocabulary and durable facts.
// It imports nothing from the rest of the module.
package domain

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// SessionID identifies one crew member's working session.
type SessionID string

// NewSessionID returns a short random id such as "m-3f9a1c".
func NewSessionID() SessionID {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("domain: random id: %v", err))
	}
	return SessionID("m-" + hex.EncodeToString(b))
}

// Role is what a crew member does. It decides the default name and the board column.
type Role string

const (
	RoleCore   Role = "core"
	RoleDev    Role = "dev"
	RoleQA     Role = "qa"
	RoleReview Role = "review"
)

// ParseRole accepts a role name case-insensitively.
func ParseRole(s string) (Role, error) {
	switch Role(strings.ToLower(strings.TrimSpace(s))) {
	case RoleCore:
		return RoleCore, nil
	case RoleDev, "":
		return RoleDev, nil
	case RoleQA:
		return RoleQA, nil
	case RoleReview:
		return RoleReview, nil
	}
	return "", fmt.Errorf("unknown role %q (want core, dev, qa or review)", s)
}

// Label is the short human label shown next to a name, e.g. "QA".
func (r Role) Label() string {
	switch r {
	case RoleCore:
		return "Core"
	case RoleQA:
		return "QA"
	case RoleReview:
		return "Review"
	default:
		return "Dev"
	}
}

// Activity is the last thing the agent itself reported, via hooks or probes.
type Activity string

const (
	ActivityStarting Activity = "starting"
	ActivityActive   Activity = "active"
	ActivityIdle     Activity = "idle"
	ActivityWaiting  Activity = "waiting_input"
	ActivityBlocked  Activity = "blocked"
	ActivityExited   Activity = "exited"
	// ActivityPaused: a usage limit (or the service) stopped the agent in the
	// middle of its task; Paused says until when. Nothing is typed into it
	// until then, and it counts as neither idle nor finished.
	ActivityPaused Activity = "paused"
)

// NeedsInput reports whether a human has to act before the agent can continue.
// Automation must never type into a session in this state.
func (a Activity) NeedsInput() bool { return a == ActivityWaiting || a == ActivityBlocked }

// Asking is a menu Claude Code shows in an agent's terminal before the agent
// is running (folder trust, a new MCP server, a sign-in method...), read from
// the screen because Claude's hooks only report once a session has started.
type Asking struct {
	Question string   `json:"question"`
	Options  []string `json:"options"` // option n is chosen by pressing the digit n
	// Cursor is the option Claude Code has highlighted (1-based; 0: unknown).
	Cursor int `json:"cursor,omitempty"`
	// Notes[i] is what Claude Code says under option i+1 ("" for nothing).
	Notes []string `json:"notes,omitempty"`
	// Body is what the question is about: the command, the diff, the plan.
	Body string `json:"body,omitempty"`
	// Multi: several options may be ticked; Checked says which are now.
	Multi   bool   `json:"multi,omitempty"`
	Checked []bool `json:"checked,omitempty"`
	// Write is the option that takes your own words (1-based; 0: none).
	Write int       `json:"write,omitempty"`
	At    time.Time `json:"at"`
}

// Same reports whether b asks the same thing as a.
func (a *Asking) Same(b *Asking) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Question == b.Question && a.Body == b.Body && slices.Equal(a.Options, b.Options) && slices.Equal(a.Checked, b.Checked)
}

// SignOff is a Dev agent's finished work, summarised for your approval.
type SignOff struct {
	Head    string   `json:"head"`
	Summary string   `json:"summary,omitempty"` // the Dev's own last message
	Commits []string `json:"commits,omitempty"`
	More    int      `json:"more,omitempty"` // commits not listed
	// Merges are merge commits (the agent merging the latest base in, say);
	// what they brought in is not counted in Commits or the lines.
	Merges  []string     `json:"merges,omitempty"`
	Files   []FileChange `json:"files,omitempty"`
	Added   int          `json:"added"`
	Deleted int          `json:"deleted"`
	Dirty   bool         `json:"dirty,omitempty"`
	At      time.Time    `json:"at"`
}

// FileChange is one changed file in a SignOff.
type FileChange struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
}

// Session is the durable record of one crew member working on one mission.
// Only facts are stored here; display status is derived by Status().
type Session struct {
	ID       SessionID `json:"id"`
	Name     string    `json:"name"`
	Role     Role      `json:"role"`
	Mission  string    `json:"mission,omitempty"` // e.g. Jira key PAY-142
	Prompt   string    `json:"prompt"`
	RepoPath string    `json:"repoPath"`
	Branch   string    `json:"branch"`
	// PushTo is the branch on origin this agent's work goes to, when it is
	// not Branch: an existing pull request's branch the agent continues.
	PushTo string `json:"pushTo,omitempty"`
	// Target is the branch this work merges into (release, main, …), set
	// when the agent starts. Its PR\'s own target wins once it has a PR.
	Target     string    `json:"target,omitempty"`
	Worktree   string    `json:"worktree"`
	Runtime    string    `json:"runtime"` // tmux session name
	Activity   Activity  `json:"activity"`
	ActivityAt time.Time `json:"activityAt"`
	// ProbeFailures counts consecutive failed liveness probes. A failure is a
	// fact, never proof of death; only a confirmed-dead probe ends a session.
	ProbeFailures int  `json:"probeFailures"`
	Terminated    bool `json:"terminated"`
	// RemoteURL is the repo's origin remote, captured at spawn.
	RemoteURL string `json:"remoteUrl,omitempty"`
	// ReviewedHead is the PR head commit its Review agent last looked at;
	// a newer push sends the work back for another look.
	ReviewedHead string `json:"reviewedHead,omitempty"`
	// Asking: Claude Code is showing a menu before the agent runs.
	Asking *Asking `json:"asking,omitempty"`
	// Menu is the permission or choice menu on the agent's screen while it
	// waits on you (read from the terminal), so you answer with its own
	// options instead of guessing which key to press.
	Menu *Asking `json:"menu,omitempty"`
	// Sent: who sent each message typed into this agent.
	Sent []SentBy `json:"sent,omitempty"`
	// BaseCommit is the commit a Dev agent's branch started from: what its
	// changes are measured against.
	BaseCommit string `json:"baseCommit,omitempty"`
	// SignOff: the Dev finished and its changes wait for your approval
	// before QA or Review. ApprovedHead is the last commit you approved.
	SignOff *SignOff `json:"signOff,omitempty"`
	// PastSignOff is the sign-off an agent went back to work on before you
	// answered: a review you have open can still be finished.
	PastSignOff *SignOff `json:"pastSignOff,omitempty"`
	// Asked is what you last asked to change, kept until you approve, so the
	// next review can show it and what changed since.
	Asked *AskedChanges `json:"asked,omitempty"`
	// Paused: why the agent stopped in the middle of its task and when it
	// carries on (with ActivityPaused).
	Paused *Pause `json:"paused,omitempty"`
	// CutOff: the agent was in the middle of a step when its terminal closed.
	CutOff bool `json:"cutOff,omitempty"`
	// Resuming: Orbyte reopened the agent to carry on with its task and it
	// has not started yet.
	Resuming bool `json:"resuming,omitempty"`
	// Carried counts how many times in a row Orbyte carried the agent on
	// without it finishing a turn since.
	Carried      int    `json:"carried,omitempty"`
	ApprovedHead string `json:"approvedHead,omitempty"`
	// PR is the pull/merge request opened from this session's branch.
	PR *PullRequest `json:"pr,omitempty"`
	// LastNudge is the signature of the last CI failure sent to the agent.
	LastNudge string `json:"lastNudge,omitempty"`
	// SeenComments are review comment ids already sent to the agent.
	SeenComments []string `json:"seenComments,omitempty"`
	// Comments tracks each PR/MR comment from being sent to being answered.
	Comments []PRComment `json:"comments,omitempty"`
	// LastConflict is the head commit a merge-conflict message was sent for.
	LastConflict string `json:"lastConflict,omitempty"`
	// Transcripts holds token usage per Claude Code transcript file (a /clear
	// starts a new transcript, so a session can have several).
	Transcripts map[string]Usage `json:"transcripts,omitempty"`
	// Transcript is the Claude Code transcript the agent is writing now: the
	// source of its Chat view.
	Transcript string `json:"transcript,omitempty"`
	// Agent is the coding CLI running this session: "" or "claude" for Claude
	// Code, "codex" for OpenAI's Codex CLI.
	Agent string `json:"agent,omitempty"`
	// FirstMessage is what Orbyte types into a terminal agent once its CLI
	// is up (its role and task); cleared when sent.
	FirstMessage string `json:"firstMessage,omitempty"`
	// Model is the model this agent was launched with ("" = default).
	Model string `json:"model,omitempty"`
	// Attention says what the agent needs from a person, e.g. "Claude needs
	// your permission to use Bash: docker compose up". Empty when nothing.
	Attention string `json:"attention,omitempty"`
	// Events is the agent's recent history: messages, hand-offs, PRs, CI.
	Events []Event `json:"events,omitempty"`
	// Archived hides a stopped agent from the board and crew; it can be
	// restored.
	Archived bool `json:"archived,omitempty"`
	// Resident marks the permanent Core orchestrator the user talks to.
	Resident bool `json:"resident,omitempty"`
	// Turns counts finished agent turns (active → idle), so a plan knows when
	// a QA or Review agent has completed its pass.
	Turns int `json:"turns,omitempty"`
	// ReviewOf is the Dev session a QA or Review agent is checking.
	ReviewOf  SessionID `json:"reviewOf,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// LineComment is your comment on a line (or lines From to Line) of an
// agent's changes. Side is "old" for a line the change removes.
type LineComment struct {
	Path string `json:"path"`
	Side string `json:"side,omitempty"`
	From int    `json:"from,omitempty"`
	Line int    `json:"line,omitempty"` // 0: the file as a whole
	Code string `json:"code,omitempty"`
	Text string `json:"text"`
}

// Where is the comment's place, as an editor writes it: path:12 or path:8-12.
func (c LineComment) Where() string {
	switch {
	case c.Line <= 0:
		return c.Path
	case c.From > 0 && c.From < c.Line:
		return fmt.Sprintf("%s:%d-%d", c.Path, c.From, c.Line)
	}
	return fmt.Sprintf("%s:%d", c.Path, c.Line)
}

// AskedChanges is one "ask for changes": the commit you looked at, your note
// and your comments on lines.
type AskedChanges struct {
	Head     string        `json:"head"`
	Note     string        `json:"note,omitempty"`
	Comments []LineComment `json:"comments,omitempty"`
	At       time.Time     `json:"at"`
}

// Kinds of pause.
const (
	PauseLimit   = "limit"   // the plan's usage limit
	PauseService = "service" // the service was overloaded or had an error
)

// Pause is why an agent stopped in the middle of its task.
type Pause struct {
	Kind string `json:"kind"`
	// Text is what the agent's CLI said.
	Text string    `json:"text,omitempty"`
	At   time.Time `json:"at"`
	// Until is when it can carry on. Guess: the CLI did not say, so Orbyte
	// tries then.
	Until time.Time `json:"until"`
	Guess bool      `json:"guess,omitempty"`
	// Itself: Claude Code waits and carries on by itself.
	Itself bool `json:"itself,omitempty"`
	// Held: it stays stopped until you carry it on.
	Held bool `json:"held,omitempty"`
	// GaveUp: it stopped again each time Orbyte carried it on.
	GaveUp bool `json:"gaveUp,omitempty"`
}

// Status is the display status. It is computed on read and never stored.
type Status string

const (
	StatusStarting   Status = "starting"
	StatusWorking    Status = "working"
	StatusNeedsInput Status = "needs_input"
	StatusIdle       Status = "idle"
	StatusExited     Status = "exited"
	StatusDone       Status = "done"
	StatusPROpen     Status = "pr_open"
	StatusCIPending  Status = "ci_pending"
	StatusCIFailed   Status = "ci_failed"
	StatusPRReady    Status = "pr_ready" // CI passing, waiting for review/merge
	StatusMerged     Status = "merged"
	StatusConflict   Status = "merge_conflict"
	// StatusSignOff: the Dev is done; its changes wait for your approval
	// before QA or Review.
	StatusSignOff Status = "sign_off"
	// StatusPaused: stopped by a usage limit, carries on when it resets.
	StatusPaused Status = "paused"
)

// Status derives the display status from durable facts.
// Precedence follows the reference design: terminated (or merged), then
// needs-input, then working, then PR pipeline facts, then activity.
// Coding agents a session can run.
const (
	AgentClaude      = "claude"
	AgentCodex       = "codex"
	AgentAntigravity = "antigravity" // Google's Antigravity CLI (agy), which replaced Gemini CLI
	AgentGemini      = "gemini"      // Gemini CLI, for those still on it
	AgentOpenCode    = "opencode"
	AgentCopilot     = "copilot" // GitHub Copilot CLI
	AgentGrok        = "grok"    // xAI's Grok Build CLI
)

// TerminalAgents are the coding agents Orbyte follows from their terminal:
// it types their first task in and reads from the screen whether they are
// working, done or asking. (Claude Code and Codex report through hooks.)
var TerminalAgents = []string{AgentAntigravity, AgentGemini, AgentOpenCode, AgentCopilot, AgentGrok}

// IsTerminalAgent reports whether agent is followed from its terminal.
func IsTerminalAgent(agent string) bool {
	for _, a := range TerminalAgents {
		if a == agent {
			return true
		}
	}
	return false
}

// KnownAgent reports whether Orbyte can run agent.
func KnownAgent(agent string) bool {
	return agent == AgentClaude || agent == AgentCodex || IsTerminalAgent(agent)
}

// ViaTerminal reports whether the session's agent is followed from its terminal.
func (s Session) ViaTerminal() bool { return IsTerminalAgent(s.Agent) }

// IsCodex reports whether the session runs the Codex CLI.
func (s Session) IsCodex() bool { return s.Agent == AgentCodex }

func (s Session) Status() Status {
	switch {
	case s.PR != nil && s.PR.State == PRMerged:
		return StatusMerged
	case s.Terminated:
		return StatusDone
	case s.Asking != nil:
		return StatusNeedsInput
	case s.Activity.NeedsInput():
		return StatusNeedsInput
	case s.Activity == ActivityActive:
		return StatusWorking
	case s.Activity == ActivityPaused, s.Activity == ActivityExited && s.CutOff && s.Paused != nil:
		return StatusPaused // (a restart closed it: it is opened again when the limit resets)
	case s.SignOff != nil:
		return StatusSignOff
	case s.PR != nil && s.PR.State == PROpen && s.PR.Conflict:
		return StatusConflict
	case s.PR != nil && s.PR.State == PROpen:
		switch s.PR.CI {
		case CIFailing:
			return StatusCIFailed
		case CIPending:
			return StatusCIPending
		case CIPassing:
			return StatusPRReady
		}
		// No pipeline at all: ready once you signed off on what is pushed.
		if (s.PR.CI == CINone || s.PR.CI == "") && !s.PR.Draft && s.ApprovedHead != "" &&
			(s.PR.HeadSHA == "" || s.PR.HeadSHA == s.ApprovedHead) {
			return StatusPRReady
		}
		return StatusPROpen
	case s.Activity == ActivityExited:
		return StatusExited
	case s.Activity == ActivityActive:
		return StatusWorking
	case s.Activity == ActivityStarting:
		return StatusStarting
	default:
		return StatusIdle
	}
}

// Hands is the "In Sentry's hands" line shown on a mission card.
func (s Session) Hands() string {
	return fmt.Sprintf("In %s's hands (%s)", s.Name, s.Role.Label())
}

// Usage is token use read from an agent's Claude Code transcript.
type Usage struct {
	Input      int64    `json:"input"`
	Output     int64    `json:"output"`
	CacheWrite int64    `json:"cacheWrite"`
	CacheRead  int64    `json:"cacheRead"`
	Messages   int      `json:"messages"`
	Models     []string `json:"models,omitempty"`
	// CostUSD is what these tokens would cost at API prices (on a Claude
	// subscription you pay your plan instead). Unpriced counts messages from
	// a model Orbyte has no price for.
	CostUSD  float64          `json:"costUsd,omitempty"`
	Unpriced int              `json:"unpriced,omitempty"`
	Days     map[string]Spend `json:"days,omitempty"`    // local date "2006-01-02"
	ByModel  map[string]Spend `json:"byModel,omitempty"` // model id
}

// Spend is the tokens and API-price cost of some messages.
type Spend struct {
	Tokens   int64   `json:"tokens"`
	CostUSD  float64 `json:"costUsd"`
	Messages int     `json:"messages"`
}

// Plus adds two spends.
func (s Spend) Plus(o Spend) Spend {
	return Spend{Tokens: s.Tokens + o.Tokens, CostUSD: s.CostUSD + o.CostUSD, Messages: s.Messages + o.Messages}
}

func addSpends(a, b map[string]Spend) map[string]Spend {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make(map[string]Spend, len(a)+len(b))
	for k, v := range a {
		out[k] = out[k].Plus(v)
	}
	for k, v := range b {
		out[k] = out[k].Plus(v)
	}
	return out
}

// Add returns the sum of two usages.
func (u Usage) Add(o Usage) Usage {
	out := Usage{Input: u.Input + o.Input, Output: u.Output + o.Output, CacheWrite: u.CacheWrite + o.CacheWrite,
		CacheRead: u.CacheRead + o.CacheRead, Messages: u.Messages + o.Messages,
		CostUSD: u.CostUSD + o.CostUSD, Unpriced: u.Unpriced + o.Unpriced,
		Days: addSpends(u.Days, o.Days), ByModel: addSpends(u.ByModel, o.ByModel)}
	seen := map[string]bool{}
	for _, m := range append(append([]string{}, u.Models...), o.Models...) {
		if !seen[m] {
			seen[m] = true
			out.Models = append(out.Models, m)
		}
	}
	return out
}

// TotalUsage sums the usage of every transcript the session produced.
func (s Session) TotalUsage() Usage {
	var u Usage
	for _, t := range s.Transcripts {
		u = u.Add(t)
	}
	return u
}

// Event is one line in an agent's history.
type Event struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`           // spawn, message, needs, turn, handoff, pr, ci, review, conflict, merged, stopped
	From string    `json:"from,omitempty"` // who sent a message: You, Core, an agent name, Orbyte
	Text string    `json:"text"`
}

// MaxEvents bounds the history kept per session.
const MaxEvents = 60

// SentBy remembers who sent a message typed into an agent, by the start of
// the text the agent received, so its conversation can name the sender.
type SentBy struct {
	Key  string `json:"key"`
	From string `json:"from"`
}

// MaxSent bounds the senders remembered per session.
const MaxSent = 300

// SentKey is how a typed message is matched to the conversation: its first
// 160 characters, with whitespace collapsed.
func SentKey(text string) string {
	// Pictures: Orbyte types their paths, Claude Code shows "[Image #1]".
	text = sentImage.ReplaceAllString(text, " ")
	s := strings.Join(strings.Fields(text), " ")
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

var sentImage = regexp.MustCompile(`\[Image #\d+\]|\S*/\.orbyte/images/\S+`)

// NoteSent remembers who sent text.
func (s *Session) NoteSent(from, text string) {
	if k := SentKey(text); k != "" {
		s.Sent = append(s.Sent, SentBy{Key: k, From: from})
		if len(s.Sent) > MaxSent {
			s.Sent = s.Sent[len(s.Sent)-MaxSent:]
		}
	}
}

// AddEvent appends to the session's history, keeping the newest MaxEvents.
func (s *Session) AddEvent(kind, from, text string) {
	if len(text) > 400 {
		text = text[:400] + "…"
	}
	s.Events = append(s.Events, Event{At: time.Now(), Kind: kind, From: from, Text: text})
	if len(s.Events) > MaxEvents {
		s.Events = s.Events[len(s.Events)-MaxEvents:]
	}
}

// RemoteBranch is the branch on origin that the agent pushes to.
func (s Session) RemoteBranch() string {
	if s.PushTo != "" {
		return s.PushTo
	}
	return s.Branch
}

// Line says what a sign-off holds, in words: "1 commit and a merge, 6 files,
// +120 −30". files < 0 leaves the file count out.
func (so SignOff) Line(files int) string {
	n := len(so.Commits) + so.More
	var b strings.Builder
	switch n {
	case 0:
		b.WriteString("No commits")
	case 1:
		b.WriteString("1 commit")
	default:
		fmt.Fprintf(&b, "%d commits", n)
	}
	switch len(so.Merges) {
	case 0:
	case 1:
		b.WriteString(" and a merge")
	default:
		fmt.Fprintf(&b, " and %d merges", len(so.Merges))
	}
	if so.Dirty {
		b.WriteString(", some not committed")
	}
	switch {
	case files == 1:
		b.WriteString(", 1 file")
	case files > 1:
		fmt.Fprintf(&b, ", %d files", files)
	}
	fmt.Fprintf(&b, ", +%d −%d", so.Added, so.Deleted)
	return b.String()
}

// Clip shortens s to at most n characters.
func Clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
