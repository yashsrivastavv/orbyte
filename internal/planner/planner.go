// Package planner runs the Core flow: Core reads a ticket and the code and
// proposes a task plan; the user approves it; then each task starts as soon
// as the tasks it depends on are done.
package planner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/repos"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// Manager owns plans.
type Manager struct {
	Store    store.Store
	Sessions session.Manager
	Log      *slog.Logger
	// PlanDir is where Core writes plan files (~/.orbyte/plans).
	PlanDir string
	// OnDevStart runs when a plan starts a Dev task (e.g. move the Jira ticket).
	OnDevStart func(ctx context.Context, s domain.Session)
}

// StartRequest begins planning one mission.
type StartRequest struct {
	RepoPath string
	Key      string // Jira key; empty generates P-xxxxxx
	Ticket   string // full task text (built from Jira by the caller, or typed)
	Skip     []domain.Role
	// Force plans even when the ticket links to a different repository.
	Force bool
	// Images are pictures (absolute paths) attached to the notes.
	Images []string
}

// ParseSkip reads "qa,review" into roles; only qa and review can be skipped.
func ParseSkip(list []string) ([]domain.Role, error) {
	var out []domain.Role
	for _, item := range list {
		for _, part := range strings.Split(item, ",") {
			r := domain.Role(strings.ToLower(strings.TrimSpace(part)))
			switch r {
			case "":
				continue
			case domain.RoleQA, domain.RoleReview:
				out = append(out, r)
			default:
				return nil, fmt.Errorf("only qa and review can be skipped, not %q", part)
			}
		}
	}
	return out, nil
}

// PlanFile is where Core writes its proposal for key.
func (m Manager) PlanFile(key string) string { return filepath.Join(m.PlanDir, key+".json") }

func newKey() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return "P-" + strings.ToUpper(hex.EncodeToString(b))
}

// Start records a drafting plan and starts Core on it.
// sameTask reports whether two task texts are the same, ignoring case and spacing.
func sameTask(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	return norm(a) != "" && norm(a) == norm(b)
}

// startMu makes starting plans one at a time, so two requests at once cannot
// both pass the duplicate check.
var startMu sync.Mutex

func (m Manager) Start(ctx context.Context, req StartRequest) (domain.Plan, error) {
	startMu.Lock()
	defer startMu.Unlock()
	if strings.TrimSpace(req.Ticket) == "" {
		return domain.Plan{}, errors.New("nothing to plan: give a Jira ticket or describe the task")
	}
	if strings.TrimSpace(req.RepoPath) == "" {
		return domain.Plan{}, errors.New("choose the repository to plan in")
	}
	top, err := workspace.RepoTop(ctx, req.RepoPath)
	if err != nil {
		return domain.Plan{}, err
	}
	req.RepoPath = top
	if !req.Force {
		label := strings.ToUpper(strings.TrimSpace(req.Key))
		if err := repos.Check(ctx, label, req.Ticket, top, m.KnownRepos(ctx), m.CodeHosts()...); err != nil {
			return domain.Plan{}, err
		}
	}
	key := strings.ToUpper(strings.TrimSpace(req.Key))
	if key == "" {
		key = newKey()
	}
	if !req.Force {
		// Do not plan work an agent is already doing, or plan it twice.
		if all, err := m.Store.List(ctx); err == nil {
			for _, x := range all {
				if x.Role == domain.RoleDev && strings.EqualFold(x.Mission, key) && !x.Terminated && !x.Archived && x.Activity != domain.ActivityExited {
					return domain.Plan{}, fmt.Errorf("%s is already working on %s: send it the request instead, or plan again with --force", x.Name, key)
				}
			}
		}
		if plans, err := m.Store.ListPlans(ctx); err == nil {
			for _, p := range plans {
				open := p.Status == domain.PlanDrafting || p.Status == domain.PlanProposed || p.Status == domain.PlanApproved
				if open && p.Key == key {
					return domain.Plan{}, fmt.Errorf("plan %s is already %s: open it instead of planning again", key, p.Status)
				}
				// Without a ticket key: the same task for the same repository,
				// as a double click or a resent request would give.
				if open && req.Key == "" && p.RepoPath == req.RepoPath && sameTask(p.Ticket, req.Ticket) {
					return domain.Plan{}, fmt.Errorf("plan %s for this task is already %s: open it instead of planning again", p.Key, p.Status)
				}
			}
		}
	}
	if err := os.MkdirAll(m.PlanDir, 0o700); err != nil {
		return domain.Plan{}, err
	}
	if len(req.Skip) == 0 && m.Sessions.Settings != nil {
		// The repository's defaults from Settings, unless this plan says otherwise.
		r := m.Sessions.Settings.Repo(req.RepoPath)
		if r.SkipQA {
			req.Skip = append(req.Skip, domain.RoleQA)
		}
		if r.SkipReview {
			req.Skip = append(req.Skip, domain.RoleReview)
		}
	}
	now := time.Now()
	p := domain.Plan{Key: key, RepoPath: req.RepoPath, Ticket: req.Ticket, Skip: req.Skip, Status: domain.PlanDrafting, CreatedAt: now, UpdatedAt: now}
	if err := m.Store.CreatePlan(ctx, p); err != nil {
		return domain.Plan{}, err
	}
	core, err := m.Sessions.Spawn(ctx, session.SpawnRequest{
		RepoPath: req.RepoPath, Role: string(domain.RoleCore), Name: plannerName(ctx, m.Store), Mission: key,
		Prompt: CorePrompt(key, req.Ticket, m.PlanFile(key), repoLabel(ctx, top), req.Skip),
		Images: req.Images,
	})
	if err != nil {
		_, _ = m.Store.UpdatePlan(ctx, key, func(x *domain.Plan) error {
			x.Status, x.Feedback, x.UpdatedAt = domain.PlanFailed, "Core could not start: "+err.Error(), time.Now()
			return nil
		})
		return domain.Plan{}, err
	}
	return m.Store.UpdatePlan(ctx, key, func(x *domain.Plan) error {
		x.Core = core.ID
		return nil
	})
}

// repoLabel names a checkout for Core: its remote and folder.
func repoLabel(ctx context.Context, path string) string {
	if l := repos.Identify(ctx, path); l.Remote != "" {
		return l.Remote + " (" + path + ")"
	}
	return path
}

// KnownRepos lists the checkouts Orbyte has worked in: past sessions, plans
// and the repositories in Settings.
func (m Manager) KnownRepos(ctx context.Context) []repos.Local {
	var paths []string
	if all, err := m.Store.List(ctx); err == nil {
		for _, s := range all {
			paths = append(paths, s.RepoPath)
		}
	}
	if plans, err := m.Store.ListPlans(ctx); err == nil {
		for _, p := range plans {
			paths = append(paths, p.RepoPath)
		}
	}
	if m.Sessions.Settings != nil {
		for p := range m.Sessions.Settings.File().Repos {
			paths = append(paths, p)
		}
	}
	paths = append(paths, m.ClonedRepos()...)
	return repos.Known(ctx, paths)
}

// CloneRoot is where repositories Orbyte cloned for you live:
// <data>/repos/<host>/<owner>/<name>.
func (m Manager) CloneRoot() string {
	return filepath.Join(filepath.Dir(m.Sessions.Worktrees.Root), "repos")
}

// ClonedRepos lists the clones under CloneRoot.
func (m Manager) ClonedRepos() []string {
	var out []string
	root := m.CloneRoot()
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if d.Name() == ".git" {
			out = append(out, filepath.Dir(p))
			return filepath.SkipDir
		}
		if strings.Count(strings.TrimPrefix(p, root), string(filepath.Separator)) > 6 {
			return filepath.SkipDir
		}
		return nil
	})
	return out
}

// CodeHosts are the self-hosted GitLab / GitHub Enterprise hosts in use.
func (m Manager) CodeHosts() []string {
	if m.Sessions.Settings == nil {
		return nil
	}
	var out []string
	for _, k := range []string{"gitlabUrl", "githubApiUrl"} {
		if u, err := url.Parse(m.Sessions.Settings.Value(k, "")); err == nil && u.Hostname() != "" {
			out = append(out, u.Hostname())
		}
	}
	return out
}

// plannerName picks "Planner", "Planner-2", … so the resident Core keeps its name.
func plannerName(ctx context.Context, st store.Store) string {
	all, _ := st.List(ctx)
	taken := map[string]bool{}
	for _, s := range all {
		if !s.Terminated {
			taken[strings.ToLower(s.Name)] = true
		}
	}
	if !taken["planner"] {
		return "Planner"
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("Planner-%d", i); !taken[strings.ToLower(n)] {
			return n
		}
	}
}

// CorePrompt is the planning agent's assignment.
func CorePrompt(key, ticket, planFile, repo string, skip []domain.Role) string {
	skipNote := ""
	for _, r := range skip {
		skipNote += fmt.Sprintf("\nThe user chose to skip %s for this mission: do not include any %q tasks.", r.Label(), string(r))
	}
	return fmt.Sprintf(`Plan mission %s for the Orbyte crew. Do not change any code.

%s

You are in a checkout of %s. If the ticket is about a different repository, do not plan
it here: write no plan, change nothing, and say in one line which repository it needs. The user
will plan it again in the right checkout.

Read the relevant code in this repository, then plan the work as 1 to %d tasks:
- role "dev": implements a change on its own branch and opens a PR.
- role "qa": tests a dev task's branch and reports failures to that dev agent. Must depend on a dev task.
- role "review": reviews a dev task's branch and reports findings to that dev agent. Must depend on a dev task.

One ticket or story is ONE dev task, done end to end by one agent: its code, tests and
docs together, in one PR. Do not split a story into layers or steps (backend, frontend,
migration, tests) for different agents. Use more than one dev task only when the ticket
plainly asks for separate changes that could each ship on their own. Then add at most one
qa task and one review task per dev task.

The dev prompt must stand on its own: name the files, the expected behaviour and how to verify it.%s

Write the plan as JSON to %s, exactly in this shape:
{
  "summary": "one or two sentences: what will change and why",
  "changes": ["what the code will do differently, one short line each, at most 6, e.g. 'Payout webhooks ignore a delivery id they have seen'"],
  "target": "the branch this work merges into, only if the ticket or the team says so (e.g. release); otherwise leave it out",
  "tasks": [
    {"id": "t1", "role": "dev", "title": "short title", "prompt": "full instructions", "dependsOn": []},
    {"id": "t2", "role": "qa", "title": "short title", "prompt": "what to test", "dependsOn": ["t1"]}
  ]
}
"changes" is what the user reads to approve the plan: the end result, not your steps.

Then run: orbyte plan submit %s
If it reports a problem, fix the file and submit again. After it is accepted, wait: the user will
approve it, or send you feedback to revise the plan and submit again.`, key, ticket, repo, domain.MaxPlanTasks, skipNote, planFile, planFile)
}

// submission is what Core writes.
type submission struct {
	Summary string            `json:"summary"`
	Changes []string          `json:"changes"`
	Target  string            `json:"target"`
	Tasks   []domain.PlanTask `json:"tasks"`
}

// Submit accepts Core's plan for the session coreID. raw is the JSON file content.
func (m Manager) Submit(ctx context.Context, coreID domain.SessionID, raw []byte) (domain.Plan, error) {
	key, err := m.planForCore(ctx, coreID)
	if err != nil {
		return domain.Plan{}, err
	}
	var sub submission
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sub); err != nil {
		return domain.Plan{}, fmt.Errorf("the plan file is not valid: %w", err)
	}
	for i := range sub.Tasks {
		sub.Tasks[i].Role = domain.Role(strings.ToLower(string(sub.Tasks[i].Role)))
		sub.Tasks[i].Status, sub.Tasks[i].Session, sub.Tasks[i].Note = domain.TaskPending, "", ""
	}
	if err := domain.ValidateTasks(sub.Tasks); err != nil {
		return domain.Plan{}, err
	}
	if cur, err := m.Store.GetPlan(ctx, key); err == nil {
		for _, t := range sub.Tasks {
			if cur.Skips(t.Role) {
				return domain.Plan{}, fmt.Errorf("task %s is %s, but the user chose to skip %s for this mission; remove it", t.ID, t.Role.Label(), t.Role.Label())
			}
		}
	}
	return m.Store.UpdatePlan(ctx, key, func(p *domain.Plan) error {
		if p.Status != domain.PlanDrafting && p.Status != domain.PlanProposed {
			return fmt.Errorf("plan %s is %s and can no longer change", p.Key, p.Status)
		}
		now := time.Now()
		p.Summary, p.Tasks, p.Status, p.ProposedAt, p.UpdatedAt = strings.TrimSpace(sub.Summary), sub.Tasks, domain.PlanProposed, &now, now
		if t := strings.TrimSpace(sub.Target); t != "" && !strings.ContainsAny(t, " \t\n~^:?*[\\") && !strings.HasPrefix(t, "-") {
			p.Target = t
		}
		p.Changes = nil
		for _, c := range sub.Changes {
			if c = strings.TrimSpace(c); c != "" && len(p.Changes) < 8 {
				p.Changes = append(p.Changes, c)
			}
		}
		return nil
	})
}

func (m Manager) planForCore(ctx context.Context, coreID domain.SessionID) (string, error) {
	plans, err := m.Store.ListPlans(ctx)
	if err != nil {
		return "", err
	}
	for i := len(plans) - 1; i >= 0; i-- {
		if plans[i].Core == coreID {
			return plans[i].Key, nil
		}
	}
	return "", errors.New("this session is not planning anything; only Core submits plans")
}

// Approve accepts a proposed plan, stops Core and starts the first tasks.
func (m Manager) Approve(ctx context.Context, key string) (domain.Plan, error) {
	p, err := m.Store.UpdatePlan(ctx, strings.ToUpper(key), func(p *domain.Plan) error {
		if p.Status != domain.PlanProposed {
			return fmt.Errorf("plan %s is %s; only a proposed plan can be approved", p.Key, p.Status)
		}
		now := time.Now()
		p.Status, p.ApprovedAt, p.UpdatedAt = domain.PlanApproved, &now, now
		return nil
	})
	if err != nil {
		return p, err
	}
	if p.Core != "" {
		if _, err := m.Sessions.Kill(ctx, string(p.Core), true); err != nil {
			m.Log.Warn("plan: stop core", "plan", p.Key, "err", err)
		}
	}
	m.Advance(ctx)
	return m.Store.GetPlan(ctx, p.Key)
}

// Revise sends the user's feedback to Core, which revises and resubmits.
func (m Manager) Revise(ctx context.Context, key, feedback string) (domain.Plan, error) {
	feedback = strings.TrimSpace(feedback)
	if feedback == "" {
		return domain.Plan{}, errors.New("say what Core should change")
	}
	p, err := m.Store.GetPlan(ctx, strings.ToUpper(key))
	if err != nil {
		return p, err
	}
	if p.Status != domain.PlanProposed && p.Status != domain.PlanDrafting {
		return p, fmt.Errorf("plan %s is %s and can no longer be revised", p.Key, p.Status)
	}
	msg := fmt.Sprintf("The user asked for changes to plan %s:\n%s\n\nRevise %s and run: orbyte plan submit %s", p.Key, feedback, m.PlanFile(p.Key), m.PlanFile(p.Key))
	if _, err := m.Sessions.SendLogged(ctx, string(p.Core), "You", msg, "Asked for changes to the plan: "+feedback); err != nil {
		return p, fmt.Errorf("could not reach Core: %w", err)
	}
	return m.Store.UpdatePlan(ctx, p.Key, func(x *domain.Plan) error {
		x.Status, x.Feedback, x.Revisions, x.UpdatedAt = domain.PlanDrafting, feedback, x.Revisions+1, time.Now()
		return nil
	})
}

// Cancel drops a plan that has not started, and stops Core.
func (m Manager) Cancel(ctx context.Context, key string) (domain.Plan, error) {
	p, err := m.Store.UpdatePlan(ctx, strings.ToUpper(key), func(p *domain.Plan) error {
		if p.Status != domain.PlanDrafting && p.Status != domain.PlanProposed {
			return fmt.Errorf("plan %s is %s; stop its agents instead", p.Key, p.Status)
		}
		p.Status, p.UpdatedAt = domain.PlanRejected, time.Now()
		return nil
	})
	if err == nil && p.Core != "" {
		_, _ = m.Sessions.Kill(ctx, string(p.Core), true)
	}
	return p, err
}

// advanceMu makes advancing plans one at a time: the daemon's timer and an
// approval can both advance, and a task must start exactly once.
var advanceMu sync.Mutex

// Advance updates running tasks from their sessions and starts tasks whose
// dependencies are done. The daemon calls it every few seconds.
func (m Manager) Advance(ctx context.Context) {
	advanceMu.Lock()
	defer advanceMu.Unlock()
	plans, err := m.Store.ListPlans(ctx)
	if err != nil {
		return
	}
	for _, p := range plans {
		if p.Status != domain.PlanApproved {
			continue
		}
		if err := m.advance(ctx, p.Key); err != nil {
			m.Log.Warn("plan: advance", "plan", p.Key, "err", err)
		}
	}
}

func (m Manager) advance(ctx context.Context, key string) error {
	p, err := m.Store.GetPlan(ctx, key)
	if err != nil {
		return err
	}
	// 1. Refresh running tasks from their sessions.
	for i := range p.Tasks {
		t := &p.Tasks[i]
		if t.Status != domain.TaskRunning {
			continue
		}
		s, err := m.Store.Get(ctx, t.Session)
		if errors.Is(err, store.ErrNotFound) {
			t.Status, t.Note = domain.TaskCancelled, "You deleted its agent"
			continue
		}
		if err != nil {
			continue
		}
		t.Status, t.Note = taskState(*t, s, m.Sessions.SignOffOn())
	}
	// 2. Start tasks whose dependencies are all done.
	for i := range p.Tasks {
		t := &p.Tasks[i]
		if t.Status != domain.TaskPending || !depsDone(p, *t) {
			continue
		}
		s, err := m.startTask(ctx, p, *t)
		if err != nil {
			t.Status, t.Note = domain.TaskFailed, err.Error()
			continue
		}
		t.Status, t.Session = domain.TaskRunning, s.ID
		if t.Role == domain.RoleDev && m.OnDevStart != nil {
			m.OnDevStart(ctx, s)
		}
	}
	// 3. Settle the plan.
	done, failed, cancelled := true, false, false
	for _, t := range p.Tasks {
		if t.Status != domain.TaskDone {
			done = false
		}
		switch t.Status {
		case domain.TaskFailed:
			failed = true
		case domain.TaskCancelled:
			cancelled = true
		}
	}
	_, err = m.Store.UpdatePlan(ctx, key, func(x *domain.Plan) error {
		x.Tasks = p.Tasks
		now := time.Now()
		switch {
		case done:
			x.Status, x.CompletedAt = domain.PlanDone, &now
		case failed && !anyRunnable(p):
			x.Status, x.CompletedAt = domain.PlanFailed, &now
		case cancelled && !anyRunnable(p):
			// Only your own stops ended it: cancelled, not failed.
			x.Status, x.CompletedAt = domain.PlanRejected, &now
		}
		x.UpdatedAt = now
		return nil
	})
	return err
}

// cutOffGrace is how long a cut-off agent's task is not called failed: after
// a restart Orbyte opens the agent again and it carries on.
const cutOffGrace = 2 * time.Minute

// taskState decides whether a running task has finished, from its session.
// Dev work is done when its PR/MR is green or merged (or, with no code host,
// when the agent finished a turn). QA and Review are done after their first
// full turn, when they have reported to the Dev agent.
func taskState(t domain.PlanTask, s domain.Session, signOff bool) (domain.TaskStatus, string) {
	st := s.Status()
	// With sign-off on, Dev work is done only once you approved what it did
	// (QA and Review tasks that depend on it start after that).
	approved := !signOff || t.Role != domain.RoleDev || (s.ApprovedHead != "" && s.SignOff == nil)
	switch {
	case st == domain.StatusMerged:
		return domain.TaskDone, ""
	case !approved && !s.Terminated && s.Activity != domain.ActivityExited:
		return domain.TaskRunning, ""
	case st == domain.StatusPRReady:
		return domain.TaskDone, ""
	case s.Resuming:
		return domain.TaskRunning, ""
	case t.Role != domain.RoleDev && s.Turns > 0 && s.Activity == domain.ActivityIdle:
		return domain.TaskDone, ""
	case t.Role == domain.RoleDev && s.RemoteURL == "" && s.Turns > 0 && s.Activity == domain.ActivityIdle:
		return domain.TaskDone, ""
	case s.Terminated:
		return domain.TaskCancelled, "You stopped " + s.Name + " before it finished"
	case s.Activity == domain.ActivityExited && t.Role == domain.RoleDev && s.ApprovedHead != "":
		// You approved its work; the agent closing afterwards loses nothing
		// (its commits are on the branch, and the PR can still be opened).
		return domain.TaskDone, s.Name + " closed after you approved its work"
	case s.Activity == domain.ActivityExited && s.CutOff && (s.Paused != nil || time.Since(s.ActivityAt) < cutOffGrace):
		return domain.TaskRunning, "" // it is opened again to carry on
	case s.Activity == domain.ActivityExited:
		return domain.TaskFailed, s.Name + " exited before finishing (Claude Code closed: it was quit, crashed, or the computer restarted)"
	}
	return domain.TaskRunning, ""
}

func depsDone(p domain.Plan, t domain.PlanTask) bool {
	for _, d := range t.DependsOn {
		if dt := p.Task(d); dt == nil || dt.Status != domain.TaskDone {
			return false
		}
	}
	return true
}

// anyRunnable reports whether some task is running or could still start.
func anyRunnable(p domain.Plan) bool {
	for _, t := range p.Tasks {
		if t.Status == domain.TaskRunning {
			return true
		}
		if t.Status == domain.TaskPending {
			blocked := false
			for _, d := range t.DependsOn {
				if dt := p.Task(d); dt != nil && (dt.Status == domain.TaskFailed || dt.Status == domain.TaskCancelled) {
					blocked = true
				}
			}
			if !blocked {
				return true
			}
		}
	}
	return false
}

func (m Manager) startTask(ctx context.Context, p domain.Plan, t domain.PlanTask) (domain.Session, error) {
	if t.Role == domain.RoleDev {
		base := ""
		if dep := domain.DevDependency(p.Tasks, t); dep != "" {
			if dt := p.Task(dep); dt != nil {
				if s, err := m.Store.Get(ctx, dt.Session); err == nil {
					base = s.Branch // stack on the earlier dev task's branch
				}
			}
		}
		prompt := fmt.Sprintf("Mission %s, task %s: %s\n\n%s\n\nContext from the ticket:\n%s", p.Key, t.ID, t.Title, t.Prompt, p.Ticket)
		return m.Sessions.Spawn(ctx, session.SpawnRequest{RepoPath: p.RepoPath, Role: string(domain.RoleDev), Mission: p.Key, Prompt: prompt, BaseRef: base, By: "Plan " + p.Key, ContinuePR: p.Ticket, Target: p.Target})
	}
	dep := p.Task(domain.DevDependency(p.Tasks, t))
	if dep == nil || dep.Session == "" {
		return domain.Session{}, errors.New("its dev task has no agent")
	}
	// A checker already on that work (you started one when approving) does
	// this task: never a second QA or Review agent for the same change.
	if all, err := m.Store.List(ctx); err == nil {
		for _, c := range all {
			if c.ReviewOf == dep.Session && c.Role == t.Role && !c.Terminated && !c.Archived && c.Activity != domain.ActivityExited {
				return c, nil
			}
		}
	}
	return m.Sessions.Handoff(ctx, string(dep.Session), t.Role, "", "", t.Title+"\n"+t.Prompt)
}

// SkipRole drops every task of role from a plan that has not been approved,
// and remembers the choice so a revised plan leaves them out too.
func (m Manager) SkipRole(ctx context.Context, key string, role domain.Role) (domain.Plan, error) {
	if role != domain.RoleQA && role != domain.RoleReview {
		return domain.Plan{}, errors.New("only qa and review can be skipped")
	}
	return m.Store.UpdatePlan(ctx, strings.ToUpper(key), func(p *domain.Plan) error {
		if p.Status != domain.PlanProposed && p.Status != domain.PlanDrafting {
			return fmt.Errorf("plan %s is %s; skip only before approving", p.Key, p.Status)
		}
		if !p.Skips(role) {
			p.Skip = append(p.Skip, role)
		}
		p.Tasks, _ = domain.DropRole(p.Tasks, role)
		p.UpdatedAt = time.Now()
		return nil
	})
}
