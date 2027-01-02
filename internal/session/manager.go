// Package session spawns, renames, messages and stops crew members.
package session

import (
	"context"
	"errors"
	"fmt"
	"github.com/yashsrivastavv/orbyte/internal/agent/term"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/agent/codex"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/settings"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// Runtime is the port the manager needs from a terminal runtime.
type Runtime interface {
	Create(ctx context.Context, name, dir string, env map[string]string, argv []string) error
	Alive(ctx context.Context, name string) (bool, error)
	Send(ctx context.Context, name, text string) error
	Keys(ctx context.Context, name, key string) error
	Kill(ctx context.Context, name string) error
	AttachArgv(name string) []string
	Capture(ctx context.Context, name string) (string, error)
	// Screen is what is visible right now, without scrollback.
	Screen(ctx context.Context, name string) (string, error)
}

// Manager owns session commands. Activity facts go through Lifecycle.
type Manager struct {
	Store     store.Store
	Lifecycle lifecycle.Manager
	Worktrees workspace.Manager
	Runtime   Runtime
	Agent     claudecode.Adapter
	// Codex launches the Codex CLI for roles set to it in Settings.
	Codex codex.Adapter
	// TrustCodexFolder marks a worktree as trusted in Codex. Nil: skip.
	TrustCodexFolder func(dir string) error
	OrbyteBin        string // absolute path the agent hooks call
	Addr             string // daemon address passed to hooks
	// MaxLive caps how many agents run at once (0 = no cap). Settings, when
	// set, takes its place.
	MaxLive int
	// Settings holds what you change on the Settings page (and the shell).
	Settings *settings.Store
	// SCM opens PRs/MRs on the repo's code host.
	SCM scm.Router
	// Models is the default model per role ("" key: every role), from
	// ORBYTE_MODEL and ORBYTE_MODEL_<ROLE>.
	Models map[domain.Role]string
	// SignOffGate, without Settings, makes finished Dev work wait for your
	// approval before QA or Review (Settings: on by default).
	SignOffGate bool
	// TrustFolder marks a folder Orbyte made as trusted in Claude Code, so
	// the agent does not stop at "Do you trust this folder?". Nil: skip.
	TrustFolder func(dir string) error
}

// trust runs TrustFolder; a failure only means Claude may ask, so the
// agent still starts and the event log says why it might be waiting.
func (m Manager) trust(ctx context.Context, id domain.SessionID, dir string) {
	if m.TrustFolder == nil {
		return
	}
	if err := m.TrustFolder(dir); err != nil {
		_, _ = m.Store.Update(ctx, id, func(s *domain.Session) error {
			s.AddEvent("warning", "", "Could not mark this folder as trusted in Claude Code ("+err.Error()+"). If it asks whether you trust the folder, open the agent and choose Yes.")
			return nil
		})
	}
}

// ErrAmbiguous means a name matched more than one live session.
var ErrAmbiguous = errors.New("name matches more than one session; use the id")

// SpawnRequest starts one crew member on one task.
type SpawnRequest struct {
	RepoPath string
	Prompt   string
	Role     string
	Name     string
	Mission  string
	// BaseRef starts the worktree from this branch instead of the repo's
	// base branch.
	BaseRef string
	// ReviewOf marks a Review agent reviewing another session.
	ReviewOf domain.SessionID
	// By says who started it: You, Core, or the agent handing work over.
	By string
	// Model for this agent; empty uses Models[role], then Claude's default.
	Model string
	// Agent picks the coding CLI: "claude" or "codex"; empty uses Settings.
	Agent string
	// Again starts a Dev agent on a ticket another live Dev agent already has.
	Again bool
	// ContinuePR is text that may link an existing pull or merge request to
	// continue (the plan's ticket, say). Links in Prompt count too.
	ContinuePR string
	// Target is the branch the work merges into (default: the repository\'s
	// base branch). New agents start from it.
	Target string
	// Images are pictures (absolute paths) to give the agent with its task:
	// they are copied into its folder and their paths added to the prompt.
	Images []string
}

// ImageDir is where an agent's pictures live in its folder (kept out of git).
const ImageDir = ".orbyte/images"

// attachImages copies pictures into the worktree and returns the prompt
// with their new paths.
func attachImages(ctx context.Context, wt, prompt string, images []string) (string, error) {
	if len(images) == 0 {
		return prompt, nil
	}
	dir := filepath.Join(wt, ImageDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return prompt, err
	}
	_ = workspace.Exclude(ctx, wt, ".orbyte/")
	var paths []string
	for _, src := range images {
		raw, err := os.ReadFile(src)
		if err != nil {
			return prompt, err
		}
		dst := filepath.Join(dir, filepath.Base(src))
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			return prompt, err
		}
		paths = append(paths, dst)
	}
	return strings.TrimRight(prompt, "\n") + "\n\nPictures attached to this task (open each one, they are part of it):\n- " + strings.Join(paths, "\n- ") + "\n", nil
}

// Resolve finds a session by id, or by name among sessions that are not terminated.
func (m Manager) Resolve(ctx context.Context, ref string) (domain.Session, error) {
	ref = strings.TrimSpace(ref)
	if s, err := m.Store.Get(ctx, domain.SessionID(ref)); err == nil {
		return s, nil
	}
	all, err := m.Store.List(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	var hits []domain.Session
	for _, s := range all {
		if !s.Terminated && strings.EqualFold(s.Name, ref) {
			hits = append(hits, s)
		}
	}
	if len(hits) == 0 {
		// No running agent has that name: a stopped one may, if only one does.
		for _, s := range all {
			if s.Terminated && strings.EqualFold(s.Name, ref) {
				hits = append(hits, s)
			}
		}
	}
	switch len(hits) {
	case 0:
		return domain.Session{}, store.ErrNotFound
	case 1:
		return hits[0], nil
	}
	return domain.Session{}, ErrAmbiguous
}

// Spawn creates the session row first (so clients see it at once), then the
// worktree, hooks and runtime. Any failure leaves the row terminated.
func (m Manager) Spawn(ctx context.Context, req SpawnRequest) (domain.Session, error) {
	role, err := domain.ParseRole(req.Role)
	if err != nil {
		return domain.Session{}, err
	}
	top, err := workspace.RepoTop(ctx, req.RepoPath)
	if err != nil {
		return domain.Session{}, err
	}
	all, err := m.Store.List(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	if max := m.maxLive(); max > 0 {
		live := 0
		for _, s := range all {
			if !s.Terminated && s.Activity != domain.ActivityExited && s.Role != domain.RoleCore {
				live++
			}
		}
		if role != domain.RoleCore && live >= max {
			return domain.Session{}, fmt.Errorf("%d worker agents are already running (the limit is %d, ORBYTE_MAX_AGENTS=%d); stop one with `orbyte kill` first, or raise the limit in Settings", live, max, max)
		}
	}
	// One ticket, one Dev agent: a second one for the same ticket is almost
	// always a mistake (a plan and a direct start, or a repeated request).
	if role == domain.RoleDev && strings.TrimSpace(req.Mission) != "" && !req.Again && !strings.HasPrefix(req.By, "Plan ") {
		for _, s := range all {
			if s.Role == domain.RoleDev && strings.EqualFold(s.Mission, req.Mission) && !s.Terminated && !s.Archived && s.Activity != domain.ActivityExited {
				return domain.Session{}, fmt.Errorf("%w: %s is already working on %s. Send it the request (orbyte send %s \"...\"), or start another anyway with --force", ErrSameTicket, s.Name, s.Mission, s.Name)
			}
		}
	}
	if a := strings.ToLower(strings.TrimSpace(req.Agent)); a != "" && !domain.KnownAgent(a) {
		return domain.Session{}, fmt.Errorf("unknown coding agent %q: use claude, codex, %s", req.Agent, strings.Join(domain.TerminalAgents, ", "))
	}
	m.restoreRemote(ctx, top, all, marketplaceRemotes())
	var cont *domain.PullRequest
	if role == domain.RoleDev && req.BaseRef == "" {
		pr, note, err := m.existingPR(ctx, top, req.Prompt+"\n"+req.ContinuePR, all)
		if err != nil {
			return domain.Session{}, err
		}
		if pr != nil {
			cont = pr
			req.Prompt = continuePrompt(*pr) + "\n\n" + req.Prompt
		} else if note != "" {
			req.Prompt = note + "\n\n" + req.Prompt
		}
	}
	name := domain.NextName(role, all)
	if strings.TrimSpace(req.Name) != "" {
		if name, err = domain.ValidateName(req.Name); err != nil {
			return domain.Session{}, err
		}
		for _, s := range all {
			if !s.Terminated && strings.EqualFold(s.Name, name) {
				return domain.Session{}, fmt.Errorf("%s is already on the crew; pick another name", s.Name)
			}
		}
	}

	now := time.Now()
	id := domain.NewSessionID()
	rec := domain.Session{
		ID: id, Name: name, Role: role, Mission: strings.TrimSpace(req.Mission), Prompt: req.Prompt,
		RepoPath: top, Runtime: tmux.SessionName(string(id)), RemoteURL: workspace.RemoteURL(ctx, top),
		Activity: domain.ActivityStarting, ActivityAt: now, CreatedAt: now, UpdatedAt: now,
		ReviewOf: req.ReviewOf, Agent: m.agentFor(role, req.Agent),
	}
	rec.Model = m.modelFor(role, req.Model)
	if rec.Agent == domain.AgentCodex {
		rec.Model = m.codexModel(req.Model)
	}
	if rec.ViaTerminal() {
		// These CLIs pick their own model (in their settings); Claude model
		// names mean nothing to them.
		rec.Model = ""
		if spec, _ := term.For(rec.Agent); !spec.Found() {
			return domain.Session{}, fmt.Errorf("%s is not installed on this computer. Install it (%s), sign in once (it needs %s), then start the agent again", spec.Label, spec.Install, spec.Needs)
		}
	}
	if err := claudecode.ValidModel(rec.Model); err != nil {
		return domain.Session{}, err
	}
	rec.AddEvent("spawn", req.By, domain.TaskTitle(req.Prompt))
	if err := m.Store.Create(ctx, rec); err != nil {
		return domain.Session{}, err
	}

	fail := func(step string, cause error) (domain.Session, error) {
		_ = m.Runtime.Kill(ctx, rec.Runtime)
		if rec.Worktree != "" {
			_ = m.Worktrees.Remove(ctx, workspace.Worktree{RepoTop: top, Path: rec.Worktree, Branch: rec.Branch})
		}
		_, _ = m.Lifecycle.MarkTerminated(ctx, id)
		return domain.Session{}, fmt.Errorf("spawn %s: %s: %w", name, step, cause)
	}

	target := strings.TrimSpace(req.Target)
	if cont != nil && cont.BaseBranch != "" {
		target = cont.BaseBranch
	}
	if target == "" {
		target = m.repoTarget(ctx, top)
	}
	start := req.BaseRef
	if cont != nil {
		start = "origin/" + cont.HeadBranch
	}
	if start == "" {
		start = workspace.StartPoint(ctx, top, target)
	}
	wt, err := m.Worktrees.CreateFrom(ctx, top, string(id), start)
	if err != nil {
		return fail("worktree", err)
	}
	base, _ := workspace.HeadCommit(ctx, wt.Path) // what its changes are measured against
	rec, err = m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.Worktree, s.Branch, s.BaseCommit, s.Target = wt.Path, wt.Branch, base, target
		return nil
	})
	if err != nil {
		return fail("record worktree", err)
	}
	if len(req.Images) > 0 {
		if req.Prompt, err = attachImages(ctx, wt.Path, req.Prompt, req.Images); err != nil {
			return fail("attach pictures", err)
		}
		if rec, err = m.Store.Update(ctx, id, func(s *domain.Session) error { s.Prompt = req.Prompt; return nil }); err != nil {
			return fail("record pictures", err)
		}
	}
	env := agentEnv(map[string]string{"ORBYTE_SESSION_ID": string(id), "ORBYTE_ADDR": m.Addr, "ORBYTE_AGENT_NAME": name})
	var argv []string
	if rec.ViaTerminal() {
		spec, _ := term.For(rec.Agent)
		var first string
		argv, first = spec.Launch(term.LaunchConfig{Name: name, Role: role, Prompt: req.Prompt})
		if first != "" {
			if rec, err = m.Store.Update(ctx, id, func(s *domain.Session) error { s.FirstMessage = first; return nil }); err != nil {
				return fail("record first message", err)
			}
		}
	} else if rec.IsCodex() {
		argv = m.codexLaunch(ctx, rec, codex.LaunchConfig{Name: name, Role: role, Prompt: req.Prompt, Model: rec.Model})
	} else {
		if err := workspace.Exclude(ctx, wt.Path, claudecode.SettingsFile); err != nil {
			return fail("exclude hook file", err)
		}
		if err := claudecode.InstallHooks(wt.Path, m.OrbyteBin); err != nil {
			return fail("install hooks", err)
		}
		// Not fatal: without it the agent only asks more often.
		_ = m.seedApprovals(wt.Path, top)
		argv = m.Agent.LaunchCommand(claudecode.LaunchConfig{Name: name, Role: role, Prompt: req.Prompt, Model: rec.Model, Mode: m.mode(role)})
		m.trust(ctx, id, wt.Path)
	}
	m.noteRemoteChanged(ctx, id, top, rec.RemoteURL, all)
	if err := m.Runtime.Create(ctx, rec.Runtime, wt.Path, env, argv); err != nil {
		return fail("start runtime", err)
	}
	go m.watchRemote(context.WithoutCancel(ctx), id, top, rec.RemoteURL)
	if cont != nil {
		if _, err := m.Store.Update(ctx, id, func(x *domain.Session) error { x.PushTo = cont.HeadBranch; return nil }); err == nil {
			_, _ = m.Lifecycle.ApplyPR(ctx, id, *cont)
		}
	}
	if !rec.IsCodex() && !rec.ViaTerminal() {
		go m.checkMode(context.WithoutCancel(ctx), id, m.mode(role))
	}
	return m.Store.Get(ctx, id)
}

// checkMode tells you when Claude Code did not start in the mode you chose:
// it starts in Manual when auto mode is not available to the session (the
// plan, an admin setting, the gateway or the model).
// A repository's origin is shared by your checkout and every agent's
// worktree (they share one .git/config). Orbyte only ever reads it, so when
// it changes around an agent's start, something that runs when the agent
// starts (a SessionStart hook or plugin in ~/.claude, a setup script)
// rewrote it. These two checks say so, naming the agent, instead of
// leaving pushes and pull requests to go to the wrong repository.

// watchRemote re-reads the repo's origin shortly after an agent starts.
func (m Manager) watchRemote(ctx context.Context, id domain.SessionID, top, before string) {
	if before == "" {
		return
	}
	for _, wait := range []time.Duration{3 * time.Second, 7 * time.Second, 20 * time.Second, 60 * time.Second} {
		time.Sleep(wait)
		now := workspace.RemoteURL(ctx, top)
		if now == before || now == "" {
			continue
		}
		if all, err := m.Store.List(ctx); err == nil && m.restoreRemote(ctx, top, all, marketplaceRemotes()) {
			return // put back, and reported
		}
		s, err := m.Store.Get(ctx, id)
		if err != nil {
			return
		}
		m.Lifecycle.AddEvent(ctx, id, "warning", "", fmt.Sprintf(
			"%s's git remote changed right after %s started: origin was %s, now %s. Orbyte never changes remotes; something that runs when %s starts did (a SessionStart hook or plugin in ~/.claude, or a setup script). Your checkout and every agent share this setting, so pushes and PRs now go there. To undo: git -C %s remote set-url origin %s",
			filepath.Base(top), s.Name, before, now, agentApp(s), shellQuote(top), shellQuote(before)))
		return
	}
}

// noteRemoteChanged warns when origin differs from what it was when the
// last agent on this repository started.
func (m Manager) noteRemoteChanged(ctx context.Context, id domain.SessionID, top, now string, all []domain.Session) {
	var last *domain.Session
	for i := range all {
		x := &all[i]
		if x.RepoPath == top && x.RemoteURL != "" && x.ID != id && (last == nil || x.CreatedAt.After(last.CreatedAt)) {
			last = x
		}
	}
	if last == nil || now == "" || last.RemoteURL == now {
		return
	}
	m.Lifecycle.AddEvent(ctx, id, "warning", "", fmt.Sprintf(
		"%s's git remote is not what it was when %s started: origin was %s, now %s. If you did not change it, something rewrote it (Orbyte never does). To undo: git -C %s remote set-url origin %s",
		filepath.Base(top), last.Name, last.RemoteURL, now, shellQuote(top), shellQuote(last.RemoteURL)))
}

// TargetBranch is the branch s's work merges into: its PR's target once it
// has one, else what it was started for, else the repository's base branch.
// Every comparison (sign-off, PR, Review and QA) measures against this, never
// simply the default branch: a team merging into release would otherwise
// see every commit release has and master doesn't.
func (m Manager) TargetBranch(ctx context.Context, s domain.Session) string {
	switch {
	case s.PR != nil && s.PR.BaseBranch != "":
		return s.PR.BaseBranch
	case s.Target != "":
		return s.Target
	}
	dir := s.RepoPath
	if dir == "" {
		dir = s.Worktree
	}
	return m.repoTarget(ctx, dir)
}

// repoTarget is the repository's base branch setting, else origin's default.
func (m Manager) repoTarget(ctx context.Context, top string) string {
	if m.Settings != nil {
		if b := m.Settings.Repo(top).BaseBranch; b != "" {
			return b
		}
	}
	return workspace.DefaultBranch(ctx, top)
}

func hostOf(remote string) string {
	if r, err := scm.ParseRemote(remote); err == nil {
		return r.Host
	}
	return "the code host"
}

func agentApp(s domain.Session) string {
	if spec, ok := term.For(s.Agent); ok {
		return spec.Label
	}
	if s.IsCodex() {
		return "Codex"
	}
	return "Claude Code"
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " '\"$`\\!*?;&|<>()") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (m Manager) checkMode(ctx context.Context, id domain.SessionID, want string) {
	if want != "auto" {
		return
	}
	for _, wait := range []time.Duration{6 * time.Second, 12 * time.Second} {
		time.Sleep(wait)
		s, err := m.Store.Get(ctx, id)
		if err != nil || s.Terminated {
			return
		}
		screen, err := m.Runtime.Screen(ctx, s.Runtime)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
		if len(lines) > 8 {
			lines = lines[len(lines)-8:]
		}
		tail := strings.ToLower(strings.Join(lines, "\n"))
		switch {
		case strings.Contains(tail, "auto mode on"):
			return
		case strings.Contains(tail, "manual mode on") || strings.Contains(tail, "auto mode isn't") || strings.Contains(tail, "auto mode unavailable"):
			m.Lifecycle.AddEvent(ctx, id, "warning", "", "Started in Manual, not Auto: Claude Code says auto mode isn't available to this session (your plan, an admin setting, the gateway or the model). It asks before each step.")
			return
		}
	}
}

// Rename gives a crew member a new name. Names are unique among live sessions.
func (m Manager) Rename(ctx context.Context, ref, newName string) (domain.Session, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	name, err := domain.ValidateName(newName)
	if err != nil {
		return domain.Session{}, err
	}
	all, err := m.Store.List(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	for _, o := range all {
		if o.ID != s.ID && !o.Terminated && strings.EqualFold(o.Name, name) {
			return domain.Session{}, fmt.Errorf("%s is already on the crew", o.Name)
		}
	}
	return m.Store.Update(ctx, s.ID, func(x *domain.Session) error {
		x.Name, x.UpdatedAt = name, time.Now()
		return nil
	})
}

var typing sync.Map // runtime name -> *sync.Mutex

// Typing takes an agent's keyboard: a message is pasted and sent with Enter
// a moment later, and a second one pasted in between would become part of
// it. Call what it returns when done.
func Typing(runtime string) func() {
	l, _ := typing.LoadOrStore(runtime, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// Send types a message from the user into the agent's terminal.
func (m Manager) Send(ctx context.Context, ref, text string) (domain.Session, error) {
	return m.SendFrom(ctx, ref, "You", text)
}

// SendFrom types a message into the agent's terminal and notes who sent it.
func (m Manager) SendFrom(ctx context.Context, ref, from, text string) (domain.Session, error) {
	return m.SendLogged(ctx, ref, from, text, text)
}

// SendLogged types text but records logged in the agent's history (your
// words, without what Orbyte added to them).
func (m Manager) SendLogged(ctx context.Context, ref, from, text, logged string) (domain.Session, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	if s.Terminated {
		return s, fmt.Errorf("%s is no longer running", s.Name)
	}
	if strings.TrimSpace(text) == "" {
		return s, errors.New("message is empty")
	}
	if s.Activity == domain.ActivityExited {
		// Its terminal closed (it quit, or the computer restarted): open it
		// again with its conversation, then send.
		if s, err = m.relaunch(ctx, s, s.Model, true, "", "Opened again for a message (conversation kept)"); err != nil {
			return s, err
		}
	}
	// It may be at a question Claude Code asks before it runs.
	look := func() {
		m.watchStartup(ctx, s)
		if cur, err := m.Store.Get(ctx, s.ID); err == nil {
			s = cur
		}
	}
	look()
	if s.Activity == domain.ActivityStarting && s.Asking == nil {
		// Typed before its box is up, a message is lost.
		if w, ok := m.Runtime.(interface {
			WaitReady(ctx context.Context, name string, d time.Duration)
		}); ok {
			w.WaitReady(ctx, s.Runtime, 20*time.Second)
			look()
		}
	}
	defer Typing(s.Runtime)()
	if menu := m.menuInTheWay(ctx, s); menu != nil {
		// Enter would pick the menu's highlighted option instead of sending.
		_, _ = m.Lifecycle.SetMenu(ctx, s.ID, menu)
		return s, fmt.Errorf("%w: %s is waiting for an answer to “%s”. Choose one of its options above the message box, then send your message", ErrMenuOpen, s.Name, menu.Question)
	}
	if draft := m.draftInTheWay(ctx, s); draft != "" {
		// Pasting now would join the message onto what is already typed there.
		return s, fmt.Errorf("%w: %s's message box already has text typed in it, not sent: “%s”. Send or clear it in the terminal first, so your message is not joined onto it", ErrDraft, s.Name, clip(draft, 80))
	}
	if from == "" {
		from = "You"
	}
	m.Lifecycle.NoteSent(ctx, s.ID, from, logged, text)
	if err := m.Runtime.Send(ctx, s.Runtime, text); err != nil {
		if errors.Is(err, tmux.ErrNotTaken) {
			stuck.Store(s.ID, text)
			return s, fmt.Errorf("%w: %s did not take your message: it is still in its message box. Open its terminal and press Enter there", ErrDraft, s.Name)
		}
		return s, err
	}
	m.Lifecycle.AddEvent(ctx, s.ID, "message", from, logged)
	return m.Store.Get(ctx, s.ID)
}

// ErrDraft means the agent's message box holds text someone typed and has
// not sent: a new message would be joined onto it.
var ErrDraft = errors.New("unsent text in the message box")

// draftInTheWay returns the text typed in the agent's message box, or "" when
// the box is empty or only shows Claude's grey suggestion.
// HasDraft reports whether s's message box holds text someone typed and
// has not sent.
func (m Manager) HasDraft(ctx context.Context, s domain.Session) bool {
	return m.draftInTheWay(ctx, s) != ""
}

func (m Manager) draftInTheWay(ctx context.Context, s domain.Session) string {
	screen, err := m.Runtime.Screen(ctx, s.Runtime)
	if err != nil {
		return ""
	}
	box, ok := tmux.Composer(screen)
	if !ok || strings.TrimSpace(box) == "" || m.SuggestedDraft(ctx, string(s.ID)) {
		return ""
	}
	return box
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ErrSameTicket means a Dev agent already works on the ticket.
var ErrSameTicket = errors.New("this ticket already has a Dev agent")

// ErrMenuOpen means a message could not be typed: the agent shows a menu.
var ErrMenuOpen = errors.New("a question is open")

// Keys answers a permission or choice menu in the agent's terminal.
func (m Manager) Keys(ctx context.Context, ref, key string) (domain.Session, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	if s.Terminated || s.Activity == domain.ActivityExited {
		return s, fmt.Errorf("%s is no longer running", s.Name)
	}
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		// A digit only answers a menu; with none open it would be typed into
		// the message box.
		return m.Answer(ctx, ref, key)
	}
	if err := m.Runtime.Keys(ctx, s.Runtime, key); err != nil {
		return s, err
	}
	if a := s.Asking; a != nil {
		label := "Pressed " + key
		if len(key) == 1 && key[0] >= '1' && int(key[0]-'0') <= len(a.Options) {
			label = "Answered Claude Code: " + a.Options[key[0]-'1']
		}
		m.Lifecycle.AddEvent(ctx, s.ID, "message", "You", label)
		// Look again now, so the question clears without waiting for the next check.
		go func() {
			time.Sleep(700 * time.Millisecond)
			if cur, err := m.Store.Get(context.Background(), s.ID); err == nil {
				m.watchStartup(context.Background(), cur)
			}
		}()
	} else if s.Activity.NeedsInput() {
		label := map[string]string{"1": "Answered: yes (1)", "2": "Answered: option 2", "3": "Answered: no (3)", "Escape": "Answered: no (Esc)"}[key]
		if label == "" {
			label = "Pressed " + key
		}
		m.Lifecycle.AddEvent(ctx, s.ID, "message", "You", label)
	}
	return m.Store.Get(ctx, s.ID)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// KillResult reports what happened to the worktree.
type KillResult struct {
	Session         domain.Session
	WorktreeRemoved bool
	WorktreeNote    string
}

// Kill stops the agent and marks the session terminated. The worktree is only
// removed when asked and only when it has no uncommitted changes.
func (m Manager) Kill(ctx context.Context, ref string, removeWorktree bool) (KillResult, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return KillResult{}, err
	}
	if err := m.Runtime.Kill(ctx, s.Runtime); err != nil {
		return KillResult{}, fmt.Errorf("stop %s: %w", s.Name, err)
	}
	s, err = m.Lifecycle.MarkTerminated(ctx, s.ID)
	if err != nil {
		return KillResult{}, err
	}
	res := KillResult{Session: s}
	if removeWorktree && s.Worktree != "" {
		err := m.Worktrees.Remove(ctx, workspace.Worktree{RepoTop: s.RepoPath, Path: s.Worktree, Branch: s.Branch})
		switch {
		case err == nil:
			res.WorktreeRemoved = true
		case errors.Is(err, workspace.ErrDirty):
			res.WorktreeNote = "worktree kept: it has uncommitted changes (" + s.Worktree + ")"
		default:
			res.WorktreeNote = "worktree kept: " + err.Error()
		}
	}
	return res, nil
}

// Probe checks one session's runtime and records the result.
func (m Manager) Probe(ctx context.Context, s domain.Session) {
	if s.Terminated || s.Runtime == "" {
		return
	}
	alive, err := m.Runtime.Alive(ctx, s.Runtime)
	result := lifecycle.ProbeAlive
	switch {
	case err != nil:
		result = lifecycle.ProbeFailed
	case !alive:
		result = lifecycle.ProbeDead
	}
	if cur, err := m.Lifecycle.ApplyProbe(ctx, s.ID, result); err == nil {
		s = cur
	}
	if result == lifecycle.ProbeAlive {
		m.watchStartup(ctx, s)
		m.WatchMenu(ctx, s)
	}
}

// PROptions controls how a PR/MR is opened.
type PROptions struct {
	Base, Title string
	Draft       bool
}

// OpenPR pushes the session's branch and opens a PR (GitHub) or MR (GitLab).
// If one is already open for the branch, it is returned instead.
func (m Manager) OpenPR(ctx context.Context, ref string, opt PROptions) (domain.Session, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	if s.Worktree == "" || s.Branch == "" {
		return s, fmt.Errorf("%s has no branch", s.Name)
	}
	repo, err := scm.ParseRemote(s.RemoteURL)
	if err != nil {
		return s, fmt.Errorf("%s: %w", s.Name, err)
	}
	prov, err := m.SCM.For(repo)
	if err != nil {
		return s, err
	}
	if dirty, err := workspace.Dirty(ctx, s.Worktree); err == nil && dirty {
		return s, fmt.Errorf("%s has uncommitted changes in %s; commit them first", s.Name, s.Worktree)
	}
	base := strings.TrimSpace(opt.Base)
	if base == "" {
		base = m.TargetBranch(ctx, s)
	}
	title := strings.TrimSpace(opt.Title)
	if title == "" {
		subject, err := workspace.FirstCommitSubject(ctx, s.Worktree, base)
		if err != nil {
			return s, err
		}
		if subject == "" {
			return s, fmt.Errorf("%s has no commits on %s yet; commit the work first", s.Name, s.Branch)
		}
		title = subject
	}
	if s.Mission != "" && !strings.Contains(title, s.Mission) {
		title = s.Mission + ": " + title
	}
	if markets := marketplaceRemotes(); isMarketplace(workspace.RemoteURL(ctx, s.Worktree), markets) {
		all, _ := m.Store.List(ctx)
		if !m.restoreRemote(ctx, s.RepoPath, all, markets) {
			return s, fmt.Errorf("not pushing: origin of %s points at a Claude Code plugin marketplace (%s), not your repository. Set it back with: git -C %s remote set-url origin <your repository's URL>",
				filepath.Base(s.RepoPath), workspace.RemoteURL(ctx, s.Worktree), shellQuote(s.RepoPath))
		}
	}
	if err := workspace.Push(ctx, s.Worktree, s.RemoteBranch()); err != nil {
		if e := err.Error(); strings.Contains(e, "403") || strings.Contains(e, "not allowed to push") || strings.Contains(e, "Permission denied") {
			return s, fmt.Errorf("the code host refused the push (403) to %s. Either origin is not your repository (check: git -C %s remote -v), or your git login for %s can't push there (an expired token in your git credentials). Git said: %w",
				workspace.RemoteURL(ctx, s.Worktree), shellQuote(s.RepoPath), hostOf(workspace.RemoteURL(ctx, s.Worktree)), err)
		}
		return s, err
	}
	// The whole task: GitHub takes 65,536 characters, GitLab far more.
	task := strings.TrimSpace(s.Prompt)
	if r := []rune(task); len(r) > 60000 {
		task = string(r[:60000]) + "\n\n(The rest of the task is in Orbyte.)"
	}
	body := fmt.Sprintf("Opened by Orbyte · %s (%s agent)\n\n**Task**\n\n%s\n", s.Name, s.Role.Label(), task)
	pr, err := prov.OpenPR(ctx, repo, scm.OpenRequest{Head: s.RemoteBranch(), Base: base, Title: title, Body: body, Draft: opt.Draft})
	if err != nil {
		return s, err
	}
	return m.Lifecycle.ApplyPR(ctx, s.ID, pr)
}

// Review starts a Review agent on a copy of a Dev agent's branch. The reviewer
// reads the diff and sends its findings straight to the Dev agent.
func (m Manager) Review(ctx context.Context, devRef, name, extra string) (domain.Session, error) {
	return m.Handoff(ctx, devRef, domain.RoleReview, name, extra, "")
}

// QA starts a QA agent on a copy of a Dev agent's branch. It writes and runs
// tests against the change and sends failures straight to the Dev agent.
func (m Manager) QA(ctx context.Context, devRef, name, extra string) (domain.Session, error) {
	return m.Handoff(ctx, devRef, domain.RoleQA, name, extra, "")
}

// Handoff starts a QA or Review agent on a copy of a Dev agent's branch.
// task, when set, is the specific assignment (e.g. from an approved plan).
// HandOver gives a Dev agent's work to QA or Review the way a person asks for
// it (dropping a card, orbyte qa/review): if a QA or Review agent of the same
// role is already on that Dev agent's work, it is asked to look again instead
// of a second one starting. fresh always starts a new one. reused reports
// which happened.
func (m Manager) HandOver(ctx context.Context, devRef string, role domain.Role, name, extra string, fresh bool) (x domain.Session, reused bool, err error) {
	dev, err := m.Resolve(ctx, devRef)
	if err != nil {
		return domain.Session{}, false, err
	}
	if !fresh && name == "" {
		if cur, ok := m.activeChecker(ctx, dev.ID, role); ok {
			var b strings.Builder
			fmt.Fprintf(&b, "Look at %s's work again: its latest commits are on branch %s", dev.Name, dev.Branch)
			if dev.PR != nil {
				fmt.Fprintf(&b, " (%s)", dev.PR.URL)
			}
			fmt.Fprintf(&b, ". See what changed with: git log %s and git diff HEAD...%s.\n", dev.Branch, dev.Branch)
			if role == domain.RoleQA {
				b.WriteString("Run your tests against it again and report to " + dev.Name + " the same way as before.")
			} else {
				b.WriteString("Review the new changes and post findings and your verdict the same way as before.")
			}
			if e := strings.TrimSpace(extra); e != "" {
				b.WriteString("\n\nAdditional instructions:\n" + e)
			}
			x, err := m.SendFrom(ctx, string(cur.ID), dev.Name, b.String())
			if err == nil {
				m.Lifecycle.AddEvent(ctx, dev.ID, "handoff", "", "Asked "+cur.Name+" ("+role.Label()+") to look again")
			}
			return x, true, err
		}
	}
	x, err = m.Handoff(ctx, dev.Name, role, name, extra, "")
	return x, false, err
}

// activeChecker finds a running QA or Review agent already on dev's work.
func (m Manager) activeChecker(ctx context.Context, dev domain.SessionID, role domain.Role) (domain.Session, bool) {
	all, err := m.Store.List(ctx)
	if err != nil {
		return domain.Session{}, false
	}
	for i := len(all) - 1; i >= 0; i-- {
		s := all[i]
		if s.ReviewOf == dev && s.Role == role && !s.Terminated && !s.Archived && s.Activity != domain.ActivityExited {
			return s, true
		}
	}
	return domain.Session{}, false
}

func (m Manager) Handoff(ctx context.Context, devRef string, role domain.Role, name, extra, task string) (domain.Session, error) {
	dev, err := m.Resolve(ctx, devRef)
	if err != nil {
		return domain.Session{}, err
	}
	if dev.Branch == "" || dev.Worktree == "" {
		return domain.Session{}, fmt.Errorf("%s has no branch to hand off", dev.Name)
	}
	if role != domain.RoleQA && role != domain.RoleReview {
		return domain.Session{}, fmt.Errorf("hand-off goes to QA or Review, not %s", role.Label())
	}
	base := m.TargetBranch(ctx, dev)
	var b strings.Builder
	if role == domain.RoleQA {
		fmt.Fprintf(&b, "Test the work of %s (%s agent) on branch %s.\n", dev.Name, dev.Role.Label(), dev.Branch)
	} else {
		fmt.Fprintf(&b, "Review the work of %s (%s agent) on branch %s.\n", dev.Name, dev.Role.Label(), dev.Branch)
	}
	if dev.PR != nil {
		fmt.Fprintf(&b, "Pull request: %s\n", dev.PR.URL)
	}
	if dev.Mission != "" {
		fmt.Fprintf(&b, "Ticket: %s\n", dev.Mission)
	}
	if t := strings.TrimSpace(task); t != "" {
		fmt.Fprintf(&b, "\nYour assignment:\n%s\n", t)
	}
	fmt.Fprintf(&b, "\nYour worktree starts at that branch. See the change with: git diff origin/%s...HEAD (or %s...HEAD if there is no remote).\n", base, base)
	fmt.Fprintf(&b, "\nThe task %s was given:\n%s\n", dev.Name, dev.Prompt)
	if role == domain.RoleQA {
		fmt.Fprintf(&b, "\nWrite tests that prove the change works, including edge cases, and run the whole test suite. Do not fix product code yourself.\n")
		fmt.Fprintf(&b, "Commit your new tests on your own branch before you send your results, in commits that contain tests only: Orbyte passes those commits to %s, who adds them to the pull request so the tests ship with the change.\n", dev.Name)
		fmt.Fprintf(&b, "\nWhen you are done, send the results to %s in one message with:\n  orbyte send %s \"<failing tests: name, command, the relevant output, and what you expected>\"\n", dev.Name, dev.Name)
		fmt.Fprintf(&b, "If everything passes, send: orbyte send %s \"QA by $ORBYTE_AGENT_NAME: all tests pass.\"\n", dev.Name)
	} else {
		fmt.Fprintf(&b, "\nPost each finding on %s's pull request, as a reviewer would, so people see it and %s gets it to fix:\n", dev.Name, dev.Name)
		fmt.Fprintf(&b, "  orbyte pr comment %s --file <path> --line <line in the new version> \"<the problem and what to change>\"\n", dev.Name)
		fmt.Fprintf(&b, "Use one command per finding; leave out --file and --line for a finding about the change as a whole.\n")
		fmt.Fprintf(&b, "When you are done, post your verdict once:\n  orbyte pr comment %s --summary \"Review by $ORBYTE_AGENT_NAME: <N findings | no changes needed>\"\n", dev.Name)
		fmt.Fprintf(&b, "If %s has no PR yet, the same commands deliver to its terminal. Do not message %s in any other way.\n", dev.Name, dev.Name)
	}
	if e := strings.TrimSpace(extra); e != "" {
		fmt.Fprintf(&b, "\nAdditional instructions:\n%s\n", e)
	}
	x, err := m.Spawn(ctx, SpawnRequest{RepoPath: dev.RepoPath, Prompt: b.String(), Role: string(role),
		Name: name, Mission: dev.Mission, BaseRef: dev.Branch, ReviewOf: dev.ID, By: dev.Name})
	if err == nil {
		m.Lifecycle.AddEvent(ctx, dev.ID, "handoff", "", "Handed to "+role.Label()+": "+x.Name)
	}
	return x, err
}

// Screen returns the recent text of the agent's terminal.
// SuggestedDraft reports whether the text in the agent's message box is a
// greyed-out suggestion from Claude Code, not something anyone typed.
// It is, when it is drawn grey, or when nobody has pressed a key in a
// terminal attached to the agent lately: only a person in a taken-over
// terminal can type into the box.
func (m Manager) SuggestedDraft(ctx context.Context, ref string) bool {
	s, err := m.Resolve(ctx, ref)
	if err != nil || s.Terminated || s.Runtime == "" {
		return false
	}
	if t, ok := stuck.Load(s.ID); ok {
		// A message Orbyte typed that Enter did not send: real, not a suggestion.
		if screen, err := m.Runtime.Screen(ctx, s.Runtime); err == nil && tmux.StillInComposer(screen, t.(string)) {
			return false
		}
		stuck.Delete(s.ID)
	}
	if in, ok := m.Runtime.(interface {
		LastInput(ctx context.Context, name string) (time.Time, error)
	}); ok {
		if last, err := in.LastInput(ctx, s.Runtime); err == nil && time.Since(last) > typedWithin {
			return true
		}
	}
	st, ok := m.Runtime.(interface {
		StyledScreen(ctx context.Context, name string) (string, error)
	})
	if !ok {
		return false
	}
	styled, err := st.StyledScreen(ctx, s.Runtime)
	return err == nil && tmux.SuggestedDraft(styled)
}

// stuck holds, per agent, a message Orbyte typed that is still in its box.
var stuck sync.Map

// typedWithin is how recent a key press in an attached terminal must be for
// text in the box to count as typed by someone.
const typedWithin = 10 * time.Minute

func (m Manager) Screen(ctx context.Context, ref string) (string, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return "", err
	}
	if s.Terminated || s.Runtime == "" {
		return "", nil
	}
	alive, err := m.Runtime.Alive(ctx, s.Runtime)
	if err != nil || !alive {
		return "", nil
	}
	return m.Runtime.Capture(ctx, s.Runtime)
}

// ResidentCore returns the running Core orchestrator, if any.
func (m Manager) ResidentCore(ctx context.Context) (domain.Session, bool) {
	all, err := m.Store.List(ctx)
	if err != nil {
		return domain.Session{}, false
	}
	for i := len(all) - 1; i >= 0; i-- {
		s := all[i]
		if s.Resident && !s.Terminated && s.Activity != domain.ActivityExited {
			return s, true
		}
	}
	return domain.Session{}, false
}

// StartCore starts the permanent Core orchestrator, or returns the running one.
// Core works from ~/.orbyte/worktrees/_core (inside the folder Claude already
// trusts) and drives the crew through the orbyte CLI.
func (m Manager) StartCore(ctx context.Context) (domain.Session, error) {
	return m.StartCoreWith(ctx, false)
}

// StartCoreWith is StartCore; unless fresh, a new Core resumes the last
// Core's conversation, so it still knows what you told it and what the crew
// did. fresh starts it with an empty conversation.
func (m Manager) StartCoreWith(ctx context.Context, fresh bool) (domain.Session, error) {
	if s, ok := m.ResidentCore(ctx); ok {
		return s, nil
	}
	dir := filepath.Join(m.Worktrees.Root, "_core")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return domain.Session{}, err
	}
	if err := claudecode.InstallHooks(dir, m.OrbyteBin); err != nil {
		return domain.Session{}, err
	}
	_ = m.seedApprovals(dir, "") // Core: Orbyte's own commands
	all, err := m.Store.List(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	name := "Core"
	for _, s := range all {
		if !s.Terminated && strings.EqualFold(s.Name, "Core") {
			name = domain.NextName(domain.RoleCore, all)
		}
	}
	now := time.Now()
	id := domain.NewSessionID()
	rec := domain.Session{
		ID: id, Name: name, Role: domain.RoleCore, Resident: true, Prompt: CoreManual,
		Worktree: dir, Runtime: tmux.SessionName(string(id)), Model: m.modelFor(domain.RoleCore, ""),
		Activity: domain.ActivityStarting, ActivityAt: now, CreatedAt: now, UpdatedAt: now,
	}
	cfg := claudecode.LaunchConfig{Name: name, Role: domain.RoleCore, Prompt: CoreManual, Model: rec.Model}
	if prev, ok := lastCoreTranscript(all); ok && !fresh {
		cfg.Resume = strings.TrimSuffix(filepath.Base(prev), ".jsonl")
		cfg.Prompt = CoreResumed
		rec.Transcript = prev
		rec.AddEvent("spawn", "", "Core is back, with its earlier conversation")
	} else {
		rec.AddEvent("spawn", "", "Core is online and watching the crew")
	}
	if err := m.Store.Create(ctx, rec); err != nil {
		return domain.Session{}, err
	}
	env := agentEnv(map[string]string{"ORBYTE_SESSION_ID": string(id), "ORBYTE_ADDR": m.Addr, "ORBYTE_AGENT_NAME": name})
	argv := m.Agent.LaunchCommand(cfg)
	m.trust(ctx, id, dir)
	if err := m.Runtime.Create(ctx, rec.Runtime, dir, env, argv); err != nil {
		_, _ = m.Lifecycle.MarkTerminated(ctx, id)
		return domain.Session{}, fmt.Errorf("start Core: %w", err)
	}
	return m.Store.Get(ctx, id)
}

// lastCoreTranscript finds the conversation of the most recent Core that
// still has its transcript on disk.
func lastCoreTranscript(all []domain.Session) (string, bool) {
	var best domain.Session
	for _, s := range all {
		if s.Role != domain.RoleCore || !s.Resident || s.Transcript == "" {
			continue
		}
		if _, err := os.Stat(s.Transcript); err != nil {
			continue
		}
		if best.ID == "" || s.CreatedAt.After(best.CreatedAt) {
			best = s
		}
	}
	return best.Transcript, best.ID != ""
}

// CoreResumed is Core's first message when it comes back with its earlier
// conversation: what may have changed, and its instructions again (they may
// be newer than the ones above).
const CoreResumed = `Orbyte restarted you. Your earlier conversation with the user is above, but the crew may have changed
since: agents may have finished, stopped or been added. Check with orbyte ls --all --json before you rely on what you
remember. Your instructions follow; where they differ from earlier ones, these win.

` + CoreManual

// CoreManual is the resident Core's first message: how to run the crew.
const CoreManual = `You are Core, the orchestrator of the Orbyte crew on this computer. The user talks to you, and you run the crew.
Never edit code, commit, or open pull requests yourself: every implementation, test and review is done by a worker agent you start or instruct.

Your tools are these shell commands:
- orbyte ls --json [--all]              every agent: name, role, status, mission, PR or MR, branch, tokens (--all: stopped ones too)
- orbyte history <name> [--last N]      an agent's conversation: its task, messages, replies and the tools it ran (stopped agents too)
- orbyte peek <name> [--lines 60]       read the end of an agent's terminal
- orbyte spawn --repo <absolute path> [--role dev|qa|review] [--issue KEY] [--mission KEY] "<task>"
- orbyte send <name> "<message>"        instruct a worker (typed into its terminal)
- orbyte qa <dev> ["focus"]             a QA agent tests that Dev agent's branch and reports to it
- orbyte review <dev> ["focus"]         a Review agent reviews that branch and posts its findings on the PR
- orbyte pr open <name>                 push a Dev agent's branch and open its PR or MR
- orbyte pr comments <name>             list open comments on that agent's PR or MR
- orbyte plan start --repo <path> [--issue KEY] [--skip qa,review] "<task>"   a planner proposes tasks
- orbyte plan show|approve|revise|skip|cancel <KEY> ...
- orbyte repos [--issue KEY]            the repositories on this computer Orbyte knows; with a ticket, which one it links to
- orbyte jira ls                        Jira tickets ready for the crew
- orbyte kill <name> [--rm-worktree]    stop an agent (only when the user asks)

You follow your crew without being asked: what changes (a worker needs input, CI failed, review comments, a
conflict, a finished turn, a green PR, a merge, an exit, a plan proposed or done) arrives on its own as an
"Orbyte update" message, a few updates at a time. For each update batch:
- If you can unblock a worker from what you know (an answer, the next step of the plan), do it with orbyte send.
- If the user must decide or act (an approval, a question only they can answer, a red CI you cannot fix), tell
  them in one or two plain lines: who, what, and what they need to do.
- A worker's question or permission request is already on the user's screen, with its options as buttons, above the
  message box of this chat. Say in a line what it asks and which option you suggest, and that they can choose it
  right here. Never tell the user to run orbyte attach, open a terminal or type a command to answer anything,
  or to press Enter in an agent's message box: if a worker needs words from the user, ask here and use orbyte send.
- A worker that finished: read its result (orbyte peek <name>) and give the user a one-line status of the
  mission, then hand it on (QA, Review, PR) if that is clearly next.
- Routine progress (CI running, a turn in the middle of the work): stay quiet. Don't repeat updates back.
If live updates are off, the same updates come at the start of the user's next message between <crew-updates>
and </crew-updates>: answer what the user wrote first, and mention an update only when it bears on their question
or needs them.
Orbyte itself sends CI failures and review comments to the Dev agent, and sends a PR back to its Review agent after
the Dev pushes fixes, so you need not do those. Hand Dev work to QA or Review when the user asks or it is clearly
next, unless the user said to skip them.
Orbyte itself is not your work. Never search the disk for Orbyte's source, edit its files, settings or binary, or
offer to change how Orbyte behaves. If the user wants Orbyte to work differently, say it is a request for Orbyte
and that they can raise it at https://github.com/yashsrivastavv/orbyte/issues; then carry on with their work. (The
one exception: the user explicitly asks the crew to work on the Orbyte repository as a project, like any other repo.)
Do not run broad searches of the whole disk (find /, find ~): look only in the repositories the crew works in.
Do not approve plans, merge, or stop agents unless the user asked you to. When a Dev agent finishes, the user signs off
its changes before QA or Review (status sign_off): never approve that for them; point them to it.

One story or ticket is one Dev agent: start it with orbyte spawn, or with orbyte plan start when the user asks for a
plan, never both for the same work, and never split one story across several Dev agents (backend, frontend, tests).
Before you start work, check whether it was done or started before: run orbyte ls --all --json and look for the same
ticket, branch, PR or task. If an agent has it, read its history (orbyte history <name>). If it is still running, send
the request to that agent with orbyte send instead of starting another. If it has stopped, start a new agent and put
what the old one did (from its history) in the new task. Tell the user which you did and why.
Work that must merge into a branch other than the repository's default (release, a hotfix branch): add
--target <branch> to orbyte spawn, so the agent starts from that branch and its PR goes there.
A ticket that links a repository not on this computer: run orbyte repos clone <its address> (it reuses an
existing checkout of it), then use the path it prints as --repo.
Changes to a pull or merge request that is already raised: put its link in the task (orbyte spawn --repo <path>
"<the changes> <PR/MR link>"). Orbyte then starts the Dev agent on that PR's branch with its earlier commits and the
agent pushes to it, so the same PR updates. Never ask for a new branch or a new PR for it, and never start a fresh
agent without the link. If the PR is merged or closed, Orbyte says so and the work goes on a new branch.

Choosing the repository: every spawn and plan needs --repo with the absolute path of the repository the user means
for that work. Never reuse another mission's repository, and never use your own folder. When the user names a repo or a
ticket, run orbyte repos (with --issue KEY for a ticket) and pick the checkout that matches. If none matches or you are
not sure, ask the user for the path; if the repository is not on this computer, ask them to clone it first.
If Orbyte refuses because the ticket points to another repository, do not add --force: use the checkout it names, or
ask the user. Use --force only when the user confirms the checkout is right.

Keep replies short: who is doing what, and what needs the user.
Reply "Ready." now and wait for the user's first instruction.`

// CommentRequest is a comment one agent (usually Review) leaves on another
// agent's PR/MR.
type CommentRequest struct {
	From    string // the commenting agent's name
	Path    string
	Line    int
	Body    string
	Summary bool // the reviewer's closing verdict
}

// CommentPR posts a review comment on a Dev agent's PR/MR, where it reaches
// the Dev agent like any other comment and stays visible to people. A
// summary is posted for the record and sent to the Dev agent directly. If the
// Dev agent has no PR yet, the comment goes to its terminal instead; the
// returned note says so.
func (m Manager) CommentPR(ctx context.Context, devRef string, req CommentRequest) (domain.Session, string, error) {
	dev, err := m.Resolve(ctx, devRef)
	if err != nil {
		return domain.Session{}, "", err
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		return dev, "", errors.New("the comment is empty")
	}
	from := strings.TrimSpace(req.From)
	if from == "" {
		from = "You"
	}
	label := from
	if a, err := m.Resolve(ctx, from); err == nil {
		label = fmt.Sprintf("%s (%s agent)", a.Name, a.Role.Label())
	}
	where := ""
	if req.Path != "" {
		where = req.Path
		if req.Line > 0 {
			where = fmt.Sprintf("%s:%d", req.Path, req.Line)
		}
	}
	if dev.PR == nil || dev.PR.State != domain.PROpen {
		msg := body
		if req.Summary {
			msg = "Review summary from " + from + ":\n" + body
		} else if where != "" {
			msg = from + " on " + where + ":\n" + body
		} else {
			msg = from + ":\n" + body
		}
		x, err := m.SendFrom(ctx, dev.Name, from, msg)
		return x, dev.Name + " has no open PR yet, so this went to its terminal.", err
	}
	repo, err := scm.ParseRemote(dev.RemoteURL)
	if err != nil {
		return dev, "", err
	}
	prov, err := m.SCM.For(repo)
	if err != nil {
		return dev, "", err
	}
	signed := fmt.Sprintf("%s\n\n<sub>%s via Orbyte</sub>", body, label)
	if req.Summary {
		signed += "\n" + domain.SummaryMarker
		req.Path, req.Line = "", 0
	}
	if err := prov.Comment(ctx, repo, *dev.PR, req.Path, req.Line, signed); err != nil {
		return dev, "", err
	}
	if req.Summary {
		// The summary is not forwarded from the PR, so deliver it here, once
		// the Dev agent is not waiting on the user.
		if dev.Activity.NeedsInput() {
			m.Lifecycle.AddEvent(ctx, dev.ID, "review", from, "Review summary (on the PR): "+body)
			return dev, dev.Name + " is waiting on you; the summary is on the PR.", nil
		}
		x, err := m.SendFrom(ctx, dev.Name, from, "Review summary from "+from+" (also on the PR):\n"+body)
		return x, "", err
	}
	m.Lifecycle.AddEvent(ctx, dev.ID, "review", from, "Commented on the PR"+map[bool]string{true: " on " + where, false: ""}[where != ""]+": "+body)
	x, err := m.Store.Get(ctx, dev.ID)
	return x, "", err
}

// maxLive is the agent limit in force.
func (m Manager) maxLive() int {
	if m.Settings != nil {
		return m.Settings.MaxAgents()
	}
	return m.MaxLive
}

// MaxAgents is the agent limit in force (0 = none).
func (m Manager) MaxAgents() int { return m.maxLive() }

func (m Manager) modelFor(role domain.Role, requested string) string {
	if requested = strings.TrimSpace(requested); requested != "" {
		return requested
	}
	if m.Settings != nil {
		return m.Settings.Model(string(role))
	}
	if v := m.Models[role]; v != "" {
		return v
	}
	return m.Models[""]
}

// mode is the permission mode a Claude Code worker starts in. Core keeps
// Claude's own mode: it plans and coordinates, it does not edit code.
func (m Manager) mode(role domain.Role) string {
	if role == domain.RoleCore || m.Settings == nil {
		return ""
	}
	return m.Settings.PermissionMode()
}

// agentFor picks the coding CLI for a new worker: the request's choice, else
// the role's setting. Core always runs on Claude Code.
func (m Manager) agentFor(role domain.Role, requested string) string {
	if role == domain.RoleCore {
		return domain.AgentClaude
	}
	if a := strings.ToLower(strings.TrimSpace(requested)); domain.KnownAgent(a) {
		return a
	}
	if m.Settings != nil {
		if a := m.Settings.Agent(string(role)); domain.KnownAgent(a) {
			return a
		}
	}
	return domain.AgentClaude
}

// codexModel is the model a Codex agent starts with. Claude model defaults
// do not apply to it.
func (m Manager) codexModel(requested string) string {
	if requested = strings.TrimSpace(requested); requested != "" {
		return requested
	}
	if m.Settings != nil {
		return m.Settings.CodexModel()
	}
	return ""
}

// codexLaunch trusts the worktree in Codex and builds its command. Orbyte's
// hooks skip Codex's hook review only when the repository brings no hooks of
// its own; otherwise the event log says how to let them run.
func (m Manager) codexLaunch(ctx context.Context, s domain.Session, cfg codex.LaunchConfig) []string {
	if m.TrustCodexFolder != nil {
		if err := m.TrustCodexFolder(s.Worktree); err != nil {
			_, _ = m.Store.Update(ctx, s.ID, func(x *domain.Session) error {
				x.AddEvent("warning", "", "Could not mark this folder as trusted in Codex ("+err.Error()+"). If it asks whether you trust the folder, open the agent and choose Trust and continue.")
				return nil
			})
		}
	}
	cfg.TrustHooks = !codex.RepoHasHooks(s.Worktree)
	if !cfg.TrustHooks {
		_, _ = m.Store.Update(ctx, s.ID, func(x *domain.Session) error {
			x.AddEvent("warning", "", "This repository has Codex hooks of its own, so Orbyte leaves Codex's hook review on. Open the agent and approve the hooks with /hooks, or Orbyte only sees its status from the terminal.")
			return nil
		})
	}
	return m.Codex.LaunchCommand(cfg)
}

// ErrBusy means the agent is in the middle of a step.
var ErrBusy = errors.New("busy")

// SetModel switches a running agent to another model. Claude Code's own
// /model command also saves the choice as your default for every new Claude
// Code session, so Orbyte instead restarts the agent with --model and
// --continue: same worktree, same conversation, new model, nothing else
// changed. A step in progress is interrupted, so that needs force.
// Restart stops an agent's Claude Code (or Codex) and starts it again in the
// same folder with its conversation kept: for a session that started before
// a sign-in or certificate was in place, or one that is stuck.
func (m Manager) Restart(ctx context.Context, ref string, force bool) (domain.Session, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	if s.Activity == domain.ActivityExited && s.CutOff {
		return m.Reopen(ctx, s, CarryOnAfterRestart, "Opened again to carry on (conversation kept)")
	}
	return m.relaunch(ctx, s, s.Model, force, "", "Restarted (conversation kept)")
}

func (m Manager) SetModel(ctx context.Context, ref, model string, force bool) (domain.Session, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	label := strings.TrimSpace(model)
	if label == "" || label == "default" {
		label = "the default model"
	}
	return m.relaunch(ctx, s, model, force, "", "Switched to "+label+" (restarted with its conversation kept)")
}

func (m Manager) relaunch(ctx context.Context, s domain.Session, model string, force bool, say, note string) (domain.Session, error) {
	model = strings.TrimSpace(model)
	if model == "default" {
		model = ""
	}
	if err := claudecode.ValidModel(model); err != nil {
		return s, err
	}
	if s.Terminated {
		return s, fmt.Errorf("%s was stopped. Start a new agent instead", s.Name)
	}
	if s.Worktree == "" {
		return s, fmt.Errorf("%s has no working folder", s.Name)
	}
	if _, err := os.Stat(s.Worktree); err != nil {
		return s, fmt.Errorf("%s's working folder is gone (%s), so it cannot be opened again", s.Name, s.Worktree)
	}
	if s.Activity == domain.ActivityActive && !force {
		return s, fmt.Errorf("%w: %s is in the middle of a step; restarting stops that step", ErrBusy, s.Name)
	}
	if err := m.Runtime.Kill(ctx, s.Runtime); err != nil {
		return s, fmt.Errorf("stop %s: %w", s.Name, err)
	}
	env := agentEnv(map[string]string{"ORBYTE_SESSION_ID": string(s.ID), "ORBYTE_ADDR": m.Addr, "ORBYTE_AGENT_NAME": s.Name})
	var argv []string
	if spec, ok := term.For(s.Agent); ok {
		argv, _ = spec.Launch(term.LaunchConfig{Name: s.Name, Role: s.Role, Continue: true})
	} else if s.IsCodex() {
		argv = m.codexLaunch(ctx, s, codex.LaunchConfig{Name: s.Name, Role: s.Role, Model: model, Continue: true})
	} else {
		// The hooks of this version of Orbyte, for an agent an older one started.
		if err := claudecode.InstallHooks(s.Worktree, m.OrbyteBin); err != nil {
			m.Lifecycle.AddEvent(ctx, s.ID, "warning", "", "Could not refresh its hooks: "+err.Error())
		}
		argv = m.Agent.LaunchCommand(claudecode.LaunchConfig{Name: s.Name, Role: s.Role, Model: model, Continue: true, Say: say, Mode: m.mode(s.Role)})
		m.trust(ctx, s.ID, s.Worktree)
	}
	remote := workspace.RemoteURL(ctx, s.RepoPath)
	if err := m.Runtime.Create(ctx, s.Runtime, s.Worktree, env, argv); err != nil {
		if s.Activity != domain.ActivityExited { // (one that had exited can be opened later)
			_, _ = m.Lifecycle.MarkTerminated(ctx, s.ID)
		}
		return s, fmt.Errorf("restart %s: %w", s.Name, err)
	}
	if s.RepoPath != "" {
		go m.watchRemote(context.WithoutCancel(ctx), s.ID, s.RepoPath, remote)
	}
	if !s.IsCodex() && !s.ViaTerminal() {
		go m.checkMode(context.WithoutCancel(ctx), s.ID, m.mode(s.Role))
	}
	return m.Store.Update(ctx, s.ID, func(x *domain.Session) error {
		now := time.Now()
		x.Model, x.Activity, x.ActivityAt, x.UpdatedAt, x.Attention, x.Menu = model, domain.ActivityStarting, now, now, "", nil
		x.CutOff, x.Paused, x.Asking, x.Resuming = false, nil, nil, say != ""
		from := "You"
		if say != "" {
			from = "Orbyte"
		}
		x.AddEvent("model", from, note)
		return nil
	})
}

// PRComments lists the open comments on an agent's PR/MR with what Orbyte
// knows about each: sent, answered.
func (m Manager) PRComments(ctx context.Context, ref string) (domain.Session, []domain.PRComment, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, nil, err
	}
	if s.PR == nil {
		return s, nil, fmt.Errorf("%s has no pull request yet", s.Name)
	}
	repo, err := scm.ParseRemote(s.RemoteURL)
	if err != nil {
		return s, nil, err
	}
	prov, err := m.SCM.For(repo)
	if err != nil {
		return s, nil, err
	}
	comments, err := prov.ReviewComments(ctx, repo, s.PR.Number)
	if err != nil {
		return s, nil, err
	}
	comments = domain.WithoutAuthorReplies(comments, s.PR.Author)
	out := make([]domain.PRComment, 0, len(comments))
	for _, c := range comments {
		pc := domain.PRComment{ReviewComment: c}
		for _, t := range s.Comments {
			if t.ID == c.ID {
				pc = t
				pc.ReviewComment = c
			}
		}
		out = append(out, pc)
	}
	return s, out, nil
}

// Archive stops an agent if it is still running (its worktree and branch
// stay) and hides it from the board and crew. Archive(false) restores it.
func (m Manager) Archive(ctx context.Context, ref string, archived bool) (domain.Session, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	if archived && s.Resident && !s.Terminated {
		return s, errors.New("stop Core before archiving it")
	}
	if archived && !s.Terminated {
		if _, err := m.Kill(ctx, string(s.ID), false); err != nil {
			return s, err
		}
	}
	return m.Store.Update(ctx, s.ID, func(x *domain.Session) error {
		if x.Archived == archived {
			return nil
		}
		x.Archived, x.UpdatedAt = archived, time.Now()
		if archived {
			x.AddEvent("archived", "You", "Archived")
		} else {
			x.AddEvent("archived", "You", "Restored from the archive")
		}
		return nil
	})
}

// DeleteResult says what Delete did beyond removing the agent's record.
type DeleteResult struct {
	Name            string `json:"name"`
	WorktreeRemoved bool   `json:"worktreeRemoved"`
	WorktreeNote    string `json:"worktreeNote,omitempty"`
}

// Delete stops an agent if it is running and removes it and its history from
// Orbyte for good. Its git branch stays. With removeWorktree its folder goes
// too, unless it has uncommitted changes.
func (m Manager) Delete(ctx context.Context, ref string, removeWorktree bool) (DeleteResult, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return DeleteResult{}, err
	}
	if s.Resident && !s.Terminated {
		return DeleteResult{}, errors.New("stop Core before deleting it")
	}
	res := DeleteResult{Name: s.Name}
	if !s.Terminated {
		k, err := m.Kill(ctx, string(s.ID), removeWorktree)
		if err != nil {
			return res, err
		}
		res.WorktreeRemoved, res.WorktreeNote = k.WorktreeRemoved, k.WorktreeNote
	} else if removeWorktree && s.Worktree != "" && !s.Resident {
		err := m.Worktrees.Remove(ctx, workspace.Worktree{RepoTop: s.RepoPath, Path: s.Worktree, Branch: s.Branch})
		switch {
		case err == nil:
			res.WorktreeRemoved = true
		case errors.Is(err, workspace.ErrDirty):
			res.WorktreeNote = "worktree kept: it has uncommitted changes (" + s.Worktree + ")"
		default:
			res.WorktreeNote = "worktree kept: " + err.Error()
		}
	}
	return res, m.Store.Delete(ctx, s.ID)
}

// SignOffOn reports whether a finished Dev's changes wait for your approval
// before going to QA or Review.
func (m Manager) SignOffOn() bool {
	if m.Settings != nil {
		return m.Settings.SignOff()
	}
	return m.SignOffGate
}

// agentEnv adds the daemon's PATH to an agent's environment. The daemon puts
// its own folder first (see cmd/orbyte), so agents run the same orbyte as the
// daemon even when it came inside Orbyte.app or a package and is not on the
// user's PATH. A tmux server started earlier would otherwise keep an old PATH.
func agentEnv(env map[string]string) map[string]string {
	if p := os.Getenv("PATH"); p != "" {
		env["PATH"] = p
	}
	return env
}
