package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// "Allow always" in Claude Code saves a rule in the agent's own folder
// (.claude/settings.local.json). Every Orbyte agent gets a new folder, so the
// rule used to be forgotten and the next agent on the same repository asked
// again. Orbyte now collects those rules per repository and gives them to
// every new agent there. You see and remove them in Settings › Agents.
// Rules your organisation makes Claude Code always ask about still ask.

var approvalsMu sync.Mutex

func (m Manager) approvalsPath() string {
	return filepath.Join(filepath.Dir(m.Worktrees.Root), "approved-commands.json")
}

func (m Manager) loadApprovals() map[string][]string {
	all := map[string][]string{}
	if raw, err := os.ReadFile(m.approvalsPath()); err == nil {
		_ = json.Unmarshal(raw, &all)
	}
	return all
}

func (m Manager) saveApprovals(all map[string][]string) error {
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	p := m.approvalsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Approvals returns the remembered rules per repository (its top folder).
func (m Manager) Approvals() map[string][]string {
	approvalsMu.Lock()
	defer approvalsMu.Unlock()
	all := m.loadApprovals()
	for _, rules := range all {
		claudecode.SortRules(rules)
	}
	return all
}

// claudeAgents are the live Claude Code agents with a folder of their own.
func claudeAgents(all []domain.Session) []domain.Session {
	var out []domain.Session
	for _, s := range all {
		if !s.Terminated && !s.IsCodex() && s.Worktree != "" && s.RepoPath != "" {
			out = append(out, s)
		}
	}
	return out
}

// HarvestApprovals remembers, per repository, the rules approved with
// "Allow always" in live agents' folders. Run it every few seconds.
func (m Manager) HarvestApprovals(ctx context.Context) {
	all, err := m.Store.List(ctx)
	if err != nil {
		return
	}
	approvalsMu.Lock()
	defer approvalsMu.Unlock()
	saved := m.loadApprovals()
	changed := false
	for _, s := range claudeAgents(all) {
		rules, err := claudecode.AllowedRules(s.Worktree)
		if err != nil {
			continue
		}
		have := map[string]bool{}
		for _, r := range saved[s.RepoPath] {
			have[r] = true
		}
		for _, r := range rules {
			if !have[r] {
				saved[s.RepoPath] = append(saved[s.RepoPath], r)
				have[r] = true
				changed = true
			}
		}
	}
	if changed {
		_ = m.saveApprovals(saved)
	}
}

// seedApprovals gives a new agent's folder Orbyte's own commands and the
// rules remembered for its repository.
func (m Manager) seedApprovals(dir, repo string) error {
	approvalsMu.Lock()
	rules := append([]string{}, claudecode.OrbyteAllowed...)
	if repo != "" {
		rules = append(rules, m.loadApprovals()[repo]...)
	}
	approvalsMu.Unlock()
	return claudecode.AddAllowed(dir, rules)
}

// RemoveApproval forgets a rule for a repository and takes it off its live
// agents, so they ask again.
func (m Manager) RemoveApproval(ctx context.Context, repo, rule string) error {
	all, err := m.Store.List(ctx)
	if err != nil {
		return err
	}
	approvalsMu.Lock()
	defer approvalsMu.Unlock()
	saved := m.loadApprovals()
	var keep []string
	for _, r := range saved[repo] {
		if r != rule {
			keep = append(keep, r)
		}
	}
	if len(keep) == 0 {
		delete(saved, repo)
	} else {
		saved[repo] = keep
	}
	if err := m.saveApprovals(saved); err != nil {
		return err
	}
	for _, s := range claudeAgents(all) {
		if s.RepoPath == repo {
			_ = claudecode.RemoveAllowed(s.Worktree, rule)
		}
	}
	return nil
}
