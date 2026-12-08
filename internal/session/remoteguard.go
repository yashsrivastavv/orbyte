package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// A Claude Code bug: its plugin-marketplace update can run git in the
// agent's folder and point that repository's origin at the marketplace (and
// add duplicate fetch lines). Every worktree shares the checkout's
// .git/config, so the checkout and the whole crew then push to the
// marketplace, and the code host answers 403. Orbyte puts origin back when
// it sees that, using the last URL it saw for the repository that is not a
// marketplace. Marketplaces are read from Claude Code's own list
// (plugins/known_marketplaces.json), never from the marketplace folders'
// git config, which the same bug can rewrite.

// marketplaceRemotes returns the git URLs of the Claude Code marketplaces.
func marketplaceRemotes() []string {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".claude")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "plugins", "known_marketplaces.json"))
	if err != nil {
		return nil
	}
	var known map[string]struct {
		Source struct {
			Source string `json:"source"`
			URL    string `json:"url"`
			Repo   string `json:"repo"`
		} `json:"source"`
	}
	if json.Unmarshal(raw, &known) != nil {
		return nil
	}
	var out []string
	for _, m := range known {
		if m.Source.URL != "" {
			out = append(out, m.Source.URL)
		}
		if m.Source.Repo != "" {
			out = append(out, "https://github.com/"+strings.TrimSuffix(m.Source.Repo, ".git")+".git")
		}
	}
	return out
}

// sameRemote compares two git remote URLs by host and path.
func sameRemote(a, b string) bool {
	ra, ea := scm.ParseRemote(a)
	rb, eb := scm.ParseRemote(b)
	if ea == nil && eb == nil {
		return scm.SameRepo(ra, rb)
	}
	return strings.TrimSuffix(strings.TrimSpace(a), ".git") == strings.TrimSuffix(strings.TrimSpace(b), ".git")
}

func isMarketplace(url string, markets []string) bool {
	for _, m := range markets {
		if sameRemote(url, m) {
			return true
		}
	}
	return false
}

// goodRemote is the newest origin recorded for top that is not a marketplace.
func goodRemote(top string, all []domain.Session, markets []string) string {
	var best domain.Session
	for _, s := range all {
		if s.RepoPath == top && s.RemoteURL != "" && !isMarketplace(s.RemoteURL, markets) && s.CreatedAt.After(best.CreatedAt) {
			best = s
		}
	}
	return best.RemoteURL
}

// GuardRemotes checks the origin of every repository with a live agent and
// puts it back if a marketplace update rewrote it. Run it every few seconds.
func (m Manager) GuardRemotes(ctx context.Context) {
	all, err := m.Store.List(ctx)
	if err != nil {
		return
	}
	markets := marketplaceRemotes()
	if len(markets) == 0 {
		return
	}
	done := map[string]bool{}
	for _, s := range all {
		if s.Terminated || s.RepoPath == "" || done[s.RepoPath] {
			continue
		}
		done[s.RepoPath] = true
		m.restoreRemote(ctx, s.RepoPath, all, markets)
	}
}

// restoreRemote fixes top's origin if it points at a marketplace, and
// reports it on the newest live agent of that repository.
func (m Manager) restoreRemote(ctx context.Context, top string, all []domain.Session, markets []string) bool {
	cur := workspace.RemoteURL(ctx, top)
	if cur == "" || !isMarketplace(cur, markets) {
		return false
	}
	var newest domain.Session
	for _, s := range all {
		if s.RepoPath == top && !s.Terminated && s.CreatedAt.After(newest.CreatedAt) {
			newest = s
		}
	}
	good := goodRemote(top, all, markets)
	if good == "" {
		if newest.ID != "" && !hasEventText(newest, "points at a Claude Code plugin marketplace") {
			m.Lifecycle.AddEvent(ctx, newest.ID, "warning", "", fmt.Sprintf(
				"%s's origin points at a Claude Code plugin marketplace (%s), so pushes go there and fail with 403. Orbyte never saw the right URL for this repository, so set it yourself: git -C %s remote set-url origin <your repository's URL>. Turning off auto-update for that marketplace in Claude Code (/plugin › Marketplaces) stops it happening again.",
				filepath.Base(top), cur, shellQuote(top)))
		}
		return false
	}
	if err := gitIn(ctx, top, "remote", "set-url", "origin", good); err != nil {
		return false
	}
	fixed := ""
	if lines := gitLines(ctx, top, "config", "--get-all", "remote.origin.fetch"); len(lines) > 1 {
		if gitIn(ctx, top, "config", "--replace-all", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*") == nil {
			fixed = " and removed the duplicate fetch lines it added"
		}
	}
	if newest.ID != "" {
		m.Lifecycle.AddEvent(ctx, newest.ID, "warning", "", fmt.Sprintf(
			"Put %s's origin back to %s%s. A Claude Code plugin marketplace update had changed it to %s (a Claude Code bug), so pushes would have gone there and failed with 403. To stop it: turn off auto-update for that marketplace in Claude Code (/plugin › Marketplaces).",
			filepath.Base(top), good, fixed, cur))
	}
	return true
}

func hasEventText(s domain.Session, text string) bool {
	for _, e := range s.Events {
		if strings.Contains(e.Text, text) {
			return true
		}
	}
	return false
}

func gitIn(ctx context.Context, dir string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Run()
}

func gitLines(ctx context.Context, dir string, args ...string) []string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return nil
	}
	return strings.Fields(strings.TrimSpace(string(out)))
}
