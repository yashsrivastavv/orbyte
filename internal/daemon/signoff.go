package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/notify"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// signOffs notices a Dev agent that finished its turn with changes you have
// not approved, and records a summary of them (SignOff) for you to approve
// before the work goes to QA or Review.
func (s *Server) signOffs(ctx context.Context, all []domain.Session) {
	if !s.Sessions.SignOffOn() {
		return
	}
	for _, x := range all {
		if x.Role != domain.RoleDev || x.Terminated || x.Archived || x.Worktree == "" || x.Turns == 0 ||
			x.Activity != domain.ActivityIdle || x.Asking != nil || x.Resuming {
			continue
		}
		if x.PR != nil && x.PR.State != domain.PROpen {
			continue // merged or closed: nothing to approve
		}
		head, err := workspace.HeadCommit(ctx, x.Worktree)
		if err != nil {
			continue
		}
		dirty, _ := workspace.Dirty(ctx, x.Worktree)
		if (head == x.ApprovedHead && !dirty) || (x.SignOff != nil && x.SignOff.Head == head) {
			continue
		}
		since := ""
		if x.PushTo != "" {
			since = x.BaseCommit // continuing an existing PR: what this agent added
		}
		ch, err := workspace.ChangesTo(ctx, x.Worktree, s.Sessions.TargetBranch(ctx, x), since)
		if err != nil || (len(ch.Commits) == 0 && len(ch.Files) == 0) {
			continue // nothing done yet
		}
		so := &domain.SignOff{Head: head, Summary: s.lastWords(x), Commits: ch.Commits, More: ch.More, Merges: ch.Merges,
			Added: ch.Added, Deleted: ch.Deleted, Dirty: ch.Dirty, At: time.Now()}
		for _, f := range ch.Files {
			so.Files = append(so.Files, domain.FileChange{Path: f.Path, Added: f.Added, Deleted: f.Deleted, Binary: f.Binary})
		}
		_, _ = s.Sessions.Store.Update(ctx, x.ID, func(cur *domain.Session) error {
			if cur.Activity != domain.ActivityIdle || cur.Terminated {
				return nil // it moved on while we looked
			}
			cur.SignOff, cur.PastSignOff = so, nil
			cur.ActivityAt = so.At
			cur.AddEvent("signoff", "", "Finished: "+so.Line(len(ch.Files))+". Waiting for your sign-off before QA or Review")
			return nil
		})
	}
}

// lastWords is the Dev's last message in its conversation: its own summary.
func (s *Server) lastWords(x domain.Session) string {
	path := s.transcriptFor(x)
	if path == "" {
		return ""
	}
	l := s.chats.get(x.ID)
	if err := l.Update(path); err != nil {
		return ""
	}
	items, _, _ := l.Snapshot(chatItems)
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == "assistant" && strings.TrimSpace(items[i].Text) != "" {
			t := strings.TrimSpace(items[i].Text)
			if r := []rune(t); len(r) > 3000 {
				t = string(r[:3000]) + "…"
			}
			return t
		}
		if items[i].Kind == "user" && i < len(items)-1 {
			break // only what it said since the last message to it
		}
	}
	return ""
}

// SignOffRequest is your answer to a finished Dev's changes.
type SignOffRequest struct {
	Action string   `json:"action"` // approve | changes
	Send   []string `json:"send"`   // with approve: qa, review (none: no checks)
	Head   string   `json:"head"`   // the commit you looked at ("": the one that waits now)
	// Comments are your comments on lines of the diff, with changes.
	Comments []domain.LineComment `json:"comments"`
	Note     string               `json:"note"` // with changes: what to change; with approve: extra for QA/Review
}

// SignOffResult says what happened.
type SignOffResult struct {
	Session  SessionDTO `json:"session"`
	Started  []string   `json:"started,omitempty"`  // checkers started or asked to look again
	Plan     string     `json:"plan,omitempty"`     // the plan that carries on
	Messages []string   `json:"messages,omitempty"` // anything that did not go to plan
}

var errNoSignOff = errors.New("nothing is waiting for your sign-off")

// waitingSignOff is the sign-off to answer: the one that waits, or the one
// you had open when the agent went back to work (a CI failure, a message).
func waitingSignOff(x domain.Session) *domain.SignOff {
	if x.SignOff != nil {
		return x.SignOff
	}
	return x.PastSignOff
}

// signOffOpen says why there is nothing to answer, or that the changes are
// no longer the ones you looked at.
func (s *Server) signOffOpen(ctx context.Context, x domain.Session, req SignOffRequest) error {
	so := waitingSignOff(x)
	if req.Action == "changes" && len(req.Comments) > 0 {
		return nil // comments on a diff can be sent at any time
	}
	switch {
	case req.Head == "" && x.SignOff == nil, so == nil:
		return fmt.Errorf("%w: %s's changes were already answered", errNoSignOff, x.Name)
	case req.Head == "" || req.Action == "changes":
		return nil
	}
	head := so.Head
	if x.SignOff == nil && x.Worktree != "" { // at work: it may have committed since
		if h, err := workspace.HeadCommit(ctx, x.Worktree); err == nil {
			head = h
		}
	}
	if req.Head != head || req.Head != so.Head {
		return fmt.Errorf("%w: %s has newer changes than the ones you are looking at. Look at them again when it is done", errNoSignOff, x.Name)
	}
	return nil
}

// answerSignOff approves a finished Dev's changes (and hands them to the
// checkers you chose, or lets its plan carry on) or sends it back with notes.
func (s *Server) answerSignOff(ctx context.Context, ref string, req SignOffRequest) (SignOffResult, error) {
	x, err := s.Sessions.Resolve(ctx, ref)
	if err != nil {
		return SignOffResult{}, err
	}
	if err := s.signOffOpen(ctx, x, req); err != nil {
		return SignOffResult{Session: s.dto(x)}, err
	}
	switch req.Action {
	case "changes":
		note := strings.TrimSpace(req.Note)
		comments, err := cleanComments(req.Comments)
		if err != nil {
			return SignOffResult{}, err
		}
		if note == "" && len(comments) == 0 {
			return SignOffResult{}, errors.New("say what to change, in a note or on the lines")
		}
		head := req.Head
		if so := waitingSignOff(x); head == "" && so != nil {
			head = so.Head
		}
		msg, logged := askMessage(note, comments, waitingSignOff(x) != nil)
		if _, err := s.Sessions.SendLogged(ctx, string(x.ID), "You", msg, logged); err != nil {
			return SignOffResult{}, err
		}
		x, _ = s.Sessions.Store.Update(ctx, x.ID, func(cur *domain.Session) error {
			cur.SignOff, cur.PastSignOff = nil, nil
			cur.Asked = &domain.AskedChanges{Head: head, Note: note, Comments: comments, At: time.Now()}
			return nil
		})
		return SignOffResult{Session: s.dto(x)}, nil
	case "approve":
	default:
		return SignOffResult{}, errors.New("action is approve or changes")
	}
	roles := map[domain.Role]bool{}
	for _, r := range req.Send {
		switch domain.Role(r) {
		case domain.RoleQA, domain.RoleReview:
			roles[domain.Role(r)] = true
		default:
			return SignOffResult{}, fmt.Errorf("send to qa or review, not %q", r)
		}
	}
	so := waitingSignOff(x)
	head := so.Head
	x, err = s.Sessions.Store.Update(ctx, x.ID, func(cur *domain.Session) error {
		if w := waitingSignOff(*cur); w == nil || w.Head != head {
			// A second click that arrived with the first: one answer counts.
			return fmt.Errorf("%w (%s)", errNoSignOff, cur.Name)
		}
		cur.Asked = nil
		cur.SignOff, cur.PastSignOff, cur.ApprovedHead, cur.ReviewedHead = nil, nil, head, head
		what := "Approved by you"
		if len(roles) > 0 {
			var names []string
			for _, r := range []domain.Role{domain.RoleQA, domain.RoleReview} {
				if roles[r] {
					names = append(names, r.Label())
				}
			}
			what += ", on to " + strings.Join(names, " and ")
		}
		cur.AddEvent("approved", "You", what)
		return nil
	})
	if err != nil {
		return SignOffResult{}, err
	}
	go s.jiraOnSignOff(context.WithoutCancel(ctx), x, so)
	res := SignOffResult{}
	// A plan's own QA and Review tasks start as the plan goes on; checkers
	// already on the work are asked to look again.
	if key := s.planOf(ctx, x.ID); key != "" {
		res.Plan = key
		for _, r := range []domain.Role{domain.RoleQA, domain.RoleReview} {
			if !s.hasChecker(ctx, x.ID, r) {
				delete(roles, r)
			}
		}
	}
	for _, r := range []domain.Role{domain.RoleQA, domain.RoleReview} {
		if !roles[r] {
			continue
		}
		c, reused, err := s.Sessions.HandOver(ctx, string(x.ID), r, "", strings.TrimSpace(req.Note), false)
		if err != nil {
			res.Messages = append(res.Messages, fmt.Sprintf("%s: %v", r.Label(), err))
			continue
		}
		verb := "started"
		if reused {
			verb = "asked to look again"
		}
		res.Started = append(res.Started, fmt.Sprintf("%s (%s) %s", c.Name, r.Label(), verb))
	}
	if s.Plans != nil && res.Plan != "" {
		s.Plans.Advance(ctx)
	}
	x, _ = s.Sessions.Store.Get(ctx, x.ID)
	res.Session = s.dto(x)
	return res, nil
}

// planOf is the key of the running plan whose task this Dev agent is doing.
func (s *Server) planOf(ctx context.Context, id domain.SessionID) string {
	plans, err := s.Sessions.Store.ListPlans(ctx)
	if err != nil {
		return ""
	}
	for _, p := range plans {
		if p.Status != domain.PlanApproved {
			continue
		}
		for _, t := range p.Tasks {
			if t.Session == id {
				return p.Key
			}
		}
	}
	return ""
}

func (s *Server) hasChecker(ctx context.Context, dev domain.SessionID, role domain.Role) bool {
	all, err := s.Sessions.Store.List(ctx)
	if err != nil {
		return false
	}
	for _, c := range all {
		if c.ReviewOf == dev && c.Role == role && !c.Terminated && !c.Archived && c.Activity != domain.ActivityExited {
			return true
		}
	}
	return false
}

// testNote is what "Send a test" sends.
func (s *Server) testNote(from string) notify.Note {
	return notify.Note{Title: "Test from " + from, Body: "Notifications from Orbyte work. You'll get one like this when an agent needs you.",
		Tag: "white_check_mark", Link: s.phoneLink("/")}
}

const maxComments = 200

// cleanComments checks the comments you wrote on lines.
func cleanComments(in []domain.LineComment) ([]domain.LineComment, error) {
	if len(in) > maxComments {
		return nil, fmt.Errorf("that is %d comments; send at most %d at once", len(in), maxComments)
	}
	var out []domain.LineComment
	for _, c := range in {
		c.Path, c.Text = strings.TrimSpace(c.Path), strings.TrimSpace(c.Text)
		if c.Path == "" || c.Text == "" || strings.ContainsAny(c.Path, "\n\r") {
			return nil, errors.New("a comment needs its file and some words")
		}
		c.Text, c.Code = domain.Clip(c.Text, 4000), domain.Clip(strings.TrimRight(c.Code, " \t\r\n"), 1200)
		out = append(out, c)
	}
	return out, nil
}

// askMessage is what the Dev gets when you ask for changes, and the line its
// history keeps.
func askMessage(note string, cs []domain.LineComment, signOff bool) (msg, logged string) {
	var b strings.Builder
	if signOff {
		b.WriteString("Before this goes to QA or Review, please change the following, then finish your turn as before:\n")
	} else {
		b.WriteString("I looked at your changes so far. Please take care of the following:\n")
	}
	if note != "" {
		b.WriteString("\n" + note + "\n")
	}
	for i, c := range cs {
		fmt.Fprintf(&b, "\n%d. %s", i+1, c.Where())
		if c.Side == "old" {
			b.WriteString(" (in the version before your change: a line you removed)")
		}
		b.WriteString("\n")
		if c.Code != "" {
			for _, l := range strings.Split(c.Code, "\n") {
				b.WriteString("   > " + l + "\n")
			}
		}
		b.WriteString("   " + strings.ReplaceAll(c.Text, "\n", "\n   ") + "\n")
	}
	if len(cs) > 0 {
		b.WriteString("\nIn your summary, say for each numbered comment what you changed, or why you left it.")
	}
	logged = "Asked for changes"
	if n := len(cs); n > 0 {
		files := map[string]bool{}
		for _, c := range cs {
			files[c.Path] = true
		}
		logged += fmt.Sprintf(" with %d comment%s on %d file%s", n, plural(n), len(files), plural(len(files)))
	}
	if note != "" {
		logged += ": " + note
	}
	return strings.TrimRight(b.String(), "\n"), logged
}

// diffOf is an agent's changes as a diff, in the same scope as its sign-off.
func (s *Server) diffOf(ctx context.Context, x domain.Session, q map[string][]string) (workspace.Diff, error) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	if x.Worktree == "" || x.Resident {
		return workspace.Diff{}, fmt.Errorf("%s has no changes of its own", x.Name)
	}
	if _, err := os.Stat(x.Worktree); err != nil {
		return workspace.Diff{}, fmt.Errorf("%s's working folder is gone, so its changes can only be seen on its branch or PR", x.Name)
	}
	o := workspace.DiffOptions{Target: s.Sessions.TargetBranch(ctx, x), Path: get("path")}
	if x.PushTo != "" {
		o.Since = x.BaseCommit
	}
	if get("since") == "asked" && x.Asked != nil {
		o.Since = x.Asked.Head
	}
	o.Context, _ = strconv.Atoi(get("context"))
	return workspace.DiffTo(ctx, x.Worktree, o)
}

func (s *Server) signOffRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/sessions/{ref}/diff", func(w http.ResponseWriter, r *http.Request) {
		x, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		d, err := s.diffOf(r.Context(), x, r.URL.Query())
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, d)
	})
	mux.HandleFunc("POST /api/v1/notify/test", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.Notifier.Test(r.Context(), s.testNote("Orbyte")))
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/signoff", func(w http.ResponseWriter, r *http.Request) {
		var req SignOffRequest
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		res, err := s.answerSignOff(r.Context(), r.PathValue("ref"), req)
		if errors.Is(err, errNoSignOff) {
			writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, res)
	})
}

// defaultChecks is what approving sends a Dev's work to unless you choose
// otherwise: QA and Review, minus what the repository skips.
func (s *Server) defaultChecks(x domain.Session) []string {
	out := []string{"qa", "review"}
	if st := s.Sessions.Settings; st != nil {
		r := st.Repo(x.RepoPath)
		out = out[:0]
		if !r.SkipQA {
			out = append(out, "qa")
		}
		if !r.SkipReview {
			out = append(out, "review")
		}
	}
	return out
}
