package claudecode

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// OrbyteAllowed are Orbyte's own commands every agent may run without asking.
// They read the crew's state or message another agent and only talk to the
// local Orbyte. Commands that start, stop or delete agents, push code or post
// to a code host (spawn, kill, rm, pr open, pr comment, model, restart) still
// ask.
var OrbyteAllowed = []string{
	"Bash(orbyte ls:*)", "Bash(orbyte list:*)", "Bash(orbyte history:*)", "Bash(orbyte peek:*)",
	"Bash(orbyte repos:*)", "Bash(orbyte version:*)", "Bash(orbyte send:*)", "Bash(orbyte jira ls:*)",
	"Bash(orbyte pr comments:*)", "Bash(orbyte plan ls:*)", "Bash(orbyte plan show:*)", "Bash(orbyte plan submit:*)",
}

// WorktreeToken stands for the agent's own folder in a remembered rule, so a
// rule approved in one agent's folder means the same in the next agent's.
const WorktreeToken = "{worktree}"

func readSettings(worktree string) (map[string]any, string, error) {
	path := filepath.Join(worktree, SettingsFile)
	settings := map[string]any{}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, path, err
	default:
		if err := json.Unmarshal(raw, &settings); err != nil {
			return nil, path, fmt.Errorf("claudecode: %s is not valid JSON: %w", path, err)
		}
	}
	return settings, path, nil
}

func writeSettings(path string, settings map[string]any) error {
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".orbyte-tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func allowList(settings map[string]any) []string {
	perms, _ := settings["permissions"].(map[string]any)
	list, _ := perms["allow"].([]any)
	var out []string
	for _, r := range list {
		if s, ok := r.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func setAllowList(settings map[string]any, rules []string) {
	perms, _ := settings["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	list := make([]any, len(rules))
	for i, r := range rules {
		list[i] = r
	}
	perms["allow"] = list
	settings["permissions"] = perms
}

// AllowedRules returns the rules approved with "Allow always" in this
// agent's folder (Claude Code writes them to its settings.local.json), with
// the folder's own path written as WorktreeToken. Orbyte's own commands are
// left out.
func AllowedRules(worktree string) ([]string, error) {
	settings, _, err := readSettings(worktree)
	if err != nil {
		return nil, err
	}
	builtin := map[string]bool{}
	for _, r := range OrbyteAllowed {
		builtin[r] = true
	}
	var out []string
	for _, r := range allowList(settings) {
		if !builtin[r] {
			out = append(out, strings.ReplaceAll(r, worktree, WorktreeToken))
		}
	}
	return out, nil
}

// AddAllowed adds rules (WorktreeToken meaning this folder) to the agent's
// approved list, keeping what is there.
func AddAllowed(worktree string, rules []string) error {
	settings, path, err := readSettings(worktree)
	if err != nil {
		return err
	}
	have := allowList(settings)
	seen := map[string]bool{}
	for _, r := range have {
		seen[r] = true
	}
	for _, r := range rules {
		r = strings.ReplaceAll(r, WorktreeToken, worktree)
		if !seen[r] {
			have = append(have, r)
			seen[r] = true
		}
	}
	setAllowList(settings, have)
	return writeSettings(path, settings)
}

// RemoveAllowed takes a rule (WorktreeToken meaning this folder) off the
// agent's approved list.
func RemoveAllowed(worktree, rule string) error {
	settings, path, err := readSettings(worktree)
	if err != nil {
		return err
	}
	rule = strings.ReplaceAll(rule, WorktreeToken, worktree)
	var keep []string
	changed := false
	for _, r := range allowList(settings) {
		if r == rule {
			changed = true
			continue
		}
		keep = append(keep, r)
	}
	if !changed {
		return nil
	}
	setAllowList(settings, keep)
	return writeSettings(path, settings)
}

// SortRules sorts rules for display: commands first, then the rest.
func SortRules(rules []string) {
	sort.SliceStable(rules, func(i, j int) bool {
		bi, bj := strings.HasPrefix(rules[i], "Bash("), strings.HasPrefix(rules[j], "Bash(")
		if bi != bj {
			return bi
		}
		return rules[i] < rules[j]
	})
}
