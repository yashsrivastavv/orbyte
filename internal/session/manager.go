// Package session spawns, renames, messages and stops crew members.
package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// Runtime is the port the manager needs from a terminal runtime.
type Runtime interface {
	Create(ctx context.Context, name, dir string, env map[string]string, argv []string) error
	Alive(ctx context.Context, name string) (bool, error)
	Send(ctx context.Context, name, text string) error
	Kill(ctx context.Context, name string) error
	AttachArgv(name string) []string
}

// Manager owns session commands. Activity facts go through Lifecycle.
type Manager struct {
	Store     store.Store
	Lifecycle lifecycle.Manager
	Worktrees workspace.Manager
	Runtime   Runtime
	Agent     claudecode.Adapter
	OrbyteBin string // absolute path the agent hooks call
	Addr      string // daemon address passed to hooks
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
		RepoPath: top, Runtime: tmux.SessionName(string(id)),
		Activity: domain.ActivityStarting, ActivityAt: now, CreatedAt: now, UpdatedAt: now,
	}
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

	wt, err := m.Worktrees.Create(ctx, top, string(id))
	if err != nil {
		return fail("worktree", err)
	}
	rec, err = m.Store.Update(ctx, id, func(s *domain.Session) error {
		s.Worktree, s.Branch = wt.Path, wt.Branch
		return nil
	})
	if err != nil {
		return fail("record worktree", err)
	}
	if err := workspace.Exclude(ctx, wt.Path, claudecode.SettingsFile); err != nil {
		return fail("exclude hook file", err)
	}
	if err := claudecode.InstallHooks(wt.Path, m.OrbyteBin); err != nil {
		return fail("install hooks", err)
	}
	env := map[string]string{"ORBYTE_SESSION_ID": string(id), "ORBYTE_ADDR": m.Addr, "ORBYTE_AGENT_NAME": name}
	argv := m.Agent.LaunchCommand(claudecode.LaunchConfig{Name: name, Role: role, Prompt: req.Prompt})
	if err := m.Runtime.Create(ctx, rec.Runtime, wt.Path, env, argv); err != nil {
		return fail("start runtime", err)
	}
	return m.Store.Get(ctx, id)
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

// Send types a message from the user into the agent's terminal.
func (m Manager) Send(ctx context.Context, ref, text string) (domain.Session, error) {
	s, err := m.Resolve(ctx, ref)
	if err != nil {
		return domain.Session{}, err
	}
	if s.Terminated || s.Activity == domain.ActivityExited {
		return s, fmt.Errorf("%s is no longer running", s.Name)
	}
	if strings.TrimSpace(text) == "" {
		return s, errors.New("message is empty")
	}
	return s, m.Runtime.Send(ctx, s.Runtime, text)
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
	_, _ = m.Lifecycle.ApplyProbe(ctx, s.ID, result)
}
