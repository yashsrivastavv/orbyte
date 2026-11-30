package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/notify"
)

// Two-way Jira sync (Settings › Jira › Keep Jira in sync, on by default).
//
// ORBYTE → Jira, as comments that start with "ORBYTE" (and status moves you
// configured):
//   - a plan you approved: its summary and tasks
//   - a Dev agent starting: the branch (moves to "Move tickets to")
//   - your sign-off: the agent's summary and the files it changed
//   - a PR/MR opening: its link (moves to "When a PR opens")
//   - a merge: its link (moves to "When merged")
//
// Jira → ORBYTE, for tickets an agent is working on:
//   - a new comment from a person goes to the Dev agent on the ticket, as soon
//     as it is not waiting on you
//   - an edited description goes to the agent too
//   - the ticket moved to a done status by someone else: you are told
//
// Like alerts, the first look only records what is there, so turning sync on
// or restarting ORBYTE never replays old news.

// jiraCommenter is the part of a tracker that can list comments.
type jiraCommenter interface {
	Comments(ctx context.Context, key string) ([]domain.IssueComment, error)
}

type jiraSyncState struct {
	Baseline bool `json:"baseline"`
	// Posted: milestones already commented ("plan:PAY-1", "merged:<session>").
	Posted  map[string]time.Time   `json:"posted"`
	Tickets map[string]*ticketSync `json:"tickets"`
}

type ticketSync struct {
	Status   string   `json:"status"`
	Group    string   `json:"group"`
	DescHash string   `json:"descHash"`
	Seen     []string `json:"seen,omitempty"` // comment IDs already handled
	// Pending: messages for the agent, kept until it is free to take them.
	Pending []string  `json:"pending,omitempty"`
	At      time.Time `json:"at"`
}

type jiraSync struct {
	mu   sync.Mutex
	last time.Time
}

// maxSyncTickets bounds how many tickets one look reads from Jira.
const maxSyncTickets = 12

func (s *Server) jiraSyncOn() bool {
	if s.Tracker == nil {
		return false
	}
	if st := s.Sessions.Settings; st != nil {
		return st.JiraSync()
	}
	return true
}

// jiraStatusFor returns the configured Jira status for key ("" for none).
func (s *Server) jiraStatusFor(key string) string {
	if st := s.Sessions.Settings; st != nil {
		return st.Value(key, "")
	}
	if key == "jira.startStatus" {
		return s.StartStatus
	}
	return ""
}

func (s *Server) jiraSyncTick(ctx context.Context) {
	if s.JiraSyncPath == "" || !s.jiraSyncOn() {
		return
	}
	s.jsync.mu.Lock()
	defer s.jsync.mu.Unlock()
	every := s.JiraSyncEvery
	if every <= 0 {
		every = time.Minute
	}
	if time.Since(s.jsync.last) < every {
		return
	}
	s.jsync.last = time.Now()

	all, err := s.Sessions.Store.List(ctx)
	if err != nil {
		return
	}
	plans, _ := s.Sessions.Store.ListPlans(ctx)
	st := s.loadJiraSync()
	first := !st.Baseline

	s.syncOutbound(ctx, &st, all, plans, first)
	s.syncInbound(ctx, &st, all, first)

	st.Baseline = true
	s.saveJiraSync(st)
}

// syncOutbound comments approved plans and merges on their tickets.
func (s *Server) syncOutbound(ctx context.Context, st *jiraSyncState, all []domain.Session, plans []domain.Plan, first bool) {
	post := func(key, mark, text, status string) {
		if _, done := st.Posted[mark]; done {
			return
		}
		st.Posted[mark] = time.Now()
		if first {
			return
		}
		if err := s.Tracker.Comment(ctx, key, text); err != nil {
			s.Log.Warn("jira sync: comment", "issue", key, "err", err)
		}
		if status != "" {
			if err := s.Tracker.Transition(ctx, key, status); err != nil {
				s.Log.Warn("jira sync: transition", "issue", key, "to", status, "err", err)
			}
		}
	}
	for _, p := range plans {
		if !isJiraKey(p.Key) || p.ApprovedAt == nil {
			continue
		}
		if p.Status != domain.PlanApproved && p.Status != domain.PlanDone {
			continue
		}
		post(p.Key, "plan:"+p.Key, planComment(p), "")
	}
	for _, x := range all {
		if x.Role != domain.RoleDev || x.Mission == "" || x.PR == nil || x.PR.State != domain.PRMerged {
			continue
		}
		kind := "Pull request"
		if x.PR.Provider == "gitlab" {
			kind = "Merge request"
		}
		text := fmt.Sprintf("ORBYTE: %s #%d merged: %s\n%s", kind, x.PR.Number, x.PR.URL, x.PR.Title)
		post(x.Mission, "merged:"+string(x.ID), text, s.jiraStatusFor("jira.doneStatus"))
	}
}

// syncInbound reads the tickets agents are working on and passes on what
// people changed there.
func (s *Server) syncInbound(ctx context.Context, st *jiraSyncState, all []domain.Session, first bool) {
	cl, _ := s.Tracker.(jiraCommenter)
	byKey := map[string][]domain.Session{}
	for _, x := range all {
		if x.Role != domain.RoleDev || x.Mission == "" || x.Terminated || x.Archived || !isJiraKey(x.Mission) {
			continue
		}
		if x.PR != nil && x.PR.State != domain.PROpen {
			continue
		}
		byKey[x.Mission] = append(byKey[x.Mission], x)
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > maxSyncTickets {
		keys = keys[:maxSyncTickets]
	}
	for _, key := range keys {
		t := st.Tickets[key]
		fresh := t == nil
		if fresh {
			t = &ticketSync{}
			st.Tickets[key] = t
		}
		t.At = time.Now()
		quiet := first || fresh // the first look at a ticket only records it
		issue, err := s.Tracker.Get(ctx, key)
		if err != nil {
			s.Log.Debug("jira sync: read ticket", "issue", key, "err", err)
			continue
		}
		hash := descHash(issue.Description)
		if !quiet && t.DescHash != "" && hash != t.DescHash {
			t.Pending = append(t.Pending, fmt.Sprintf(
				"The Jira ticket %s was edited. Its description now reads:\n\n%s\n\nCheck your work against it. If it changes what you were asked to do, say so in one line before you go on.",
				key, clip(issue.Description, 6000)))
		}
		t.DescHash = hash
		if !quiet && t.Status != "" && !strings.EqualFold(t.Status, issue.Status) && issue.StatusGroup == "done" &&
			!strings.EqualFold(issue.Status, s.jiraStatusFor("jira.doneStatus")) {
			names := make([]string, 0, len(byKey[key]))
			for _, x := range byKey[key] {
				names = append(names, x.Name)
				s.Sessions.Lifecycle.AddEvent(ctx, x.ID, "jira", "Jira", "Ticket moved to "+issue.Status+" in Jira")
			}
			if s.Notifier != nil {
				s.Notifier.Send(ctx, notify.Note{Title: key + " moved to " + issue.Status,
					Body: strings.Join(names, ", ") + " is still working on it. Stop it, or move the ticket back.",
					Tag:  "warning", Link: s.phoneLink("/m/" + string(byKey[key][0].ID))})
			}
		}
		t.Status, t.Group = issue.Status, issue.StatusGroup

		if cl != nil {
			cs, err := cl.Comments(ctx, key)
			if err != nil {
				s.Log.Debug("jira sync: read comments", "issue", key, "err", err)
			} else {
				seen := map[string]bool{}
				for _, id := range t.Seen {
					seen[id] = true
				}
				for _, c := range cs {
					if seen[c.ID] {
						continue
					}
					t.Seen = append(t.Seen, c.ID)
					if quiet || c.FromORBYTE() || strings.TrimSpace(c.Text) == "" {
						continue
					}
					who := c.Author
					if who == "" {
						who = "someone"
					}
					t.Pending = append(t.Pending, fmt.Sprintf(
						"Comment on the Jira ticket %s from %s:\n\n%s\n\nTake it into account in your work. If it changes what you were asked to do, say so in one line before you go on.",
						key, who, clip(c.Text, 4000)))
				}
				if len(t.Seen) > 200 {
					t.Seen = t.Seen[len(t.Seen)-200:]
				}
			}
		}
		s.deliverJira(ctx, key, t, byKey[key])
	}
	// Forget tickets nobody has worked on for a month.
	for k, t := range st.Tickets {
		if _, live := byKey[k]; !live && time.Since(t.At) > 30*24*time.Hour {
			delete(st.Tickets, k)
		}
	}
}

// deliverJira types pending ticket news into the newest Dev agent on the
// ticket, unless it is waiting on you (it then waits for the next look).
func (s *Server) deliverJira(ctx context.Context, key string, t *ticketSync, crew []domain.Session) {
	if len(t.Pending) == 0 || len(crew) == 0 {
		return
	}
	sort.Slice(crew, func(i, j int) bool { return crew[i].CreatedAt.After(crew[j].CreatedAt) })
	x := crew[0]
	if x.Activity == domain.ActivityExited || x.Activity.NeedsInput() || x.Asking != nil || x.SignOff != nil {
		return
	}
	text := strings.Join(t.Pending, "\n\n---\n\n")
	if _, err := s.Sessions.SendFrom(ctx, string(x.ID), "Jira", text); err != nil {
		s.Log.Warn("jira sync: tell agent", "issue", key, "agent", x.Name, "err", err)
		return
	}
	s.Log.Info("jira sync: passed ticket news to agent", "issue", key, "agent", x.Name, "items", len(t.Pending))
	t.Pending = nil
}

// jiraOnSignOff comments your approval, the agent's summary and its files.
func (s *Server) jiraOnSignOff(ctx context.Context, x domain.Session, so *domain.SignOff) {
	if !s.jiraSyncOn() || x.Mission == "" || !isJiraKey(x.Mission) || so == nil {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "ORBYTE: Changes by %s (Dev agent) approved: %d commits, %d files, +%d −%d.\n",
		x.Name, len(so.Commits), len(so.Files), so.Added, so.Deleted)
	if sum := strings.TrimSpace(so.Summary); sum != "" {
		b.WriteString("\n" + clip(sum, 8000) + "\n")
	}
	if len(so.Files) > 0 {
		b.WriteString("\nFiles:\n")
		for i, f := range so.Files {
			if i == 40 {
				fmt.Fprintf(&b, "- and %d more\n", len(so.Files)-40)
				break
			}
			fmt.Fprintf(&b, "- %s (+%d −%d)\n", f.Path, f.Added, f.Deleted)
		}
	}
	if err := s.Tracker.Comment(ctx, x.Mission, strings.TrimRight(b.String(), "\n")); err != nil {
		s.Log.Warn("jira sync: sign-off comment", "issue", x.Mission, "err", err)
	}
}

func planComment(p domain.Plan) string {
	var b strings.Builder
	b.WriteString("ORBYTE: Plan approved")
	if sum := strings.TrimSpace(p.Summary); sum != "" {
		b.WriteString(": " + sum)
	}
	b.WriteString("\n")
	for i, t := range p.Tasks {
		fmt.Fprintf(&b, "\n%d. [%s] %s", i+1, t.Role.Label(), t.Title)
	}
	return b.String()
}

// isJiraKey reports whether k looks like a Jira key (PAY-142), not a plan id
// of ORBYTE's own (P-1a2b3c) or a free-text mission.
func isJiraKey(k string) bool {
	i := strings.LastIndexByte(k, '-')
	if i < 1 || i == len(k)-1 || strings.HasPrefix(k, "P-") {
		return false
	}
	for _, r := range k[:i] {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	for _, r := range k[i+1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return k[0] >= 'A' && k[0] <= 'Z'
}

func descHash(d string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(d)))
	return hex.EncodeToString(sum[:8])
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

func (s *Server) loadJiraSync() jiraSyncState {
	var st jiraSyncState
	raw, err := os.ReadFile(s.JiraSyncPath)
	if err == nil {
		_ = json.Unmarshal(raw, &st)
	} else if !errors.Is(err, os.ErrNotExist) {
		s.Log.Warn("jira sync: read state", "err", err)
	}
	if st.Posted == nil {
		st.Posted = map[string]time.Time{}
	}
	if st.Tickets == nil {
		st.Tickets = map[string]*ticketSync{}
	}
	return st
}

func (s *Server) saveJiraSync(st jiraSyncState) {
	if len(st.Posted) > 2000 {
		keys := make([]string, 0, len(st.Posted))
		for k := range st.Posted {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return st.Posted[keys[i]].After(st.Posted[keys[j]]) })
		for _, k := range keys[2000:] {
			delete(st.Posted, k)
		}
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	tmp := s.JiraSyncPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		err = os.Rename(tmp, s.JiraSyncPath)
		if err != nil {
			s.Log.Warn("jira sync: save state", "err", err)
		}
	}
}
