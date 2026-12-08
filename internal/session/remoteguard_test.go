package session

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

// A marketplace update pointed the repo's origin at the marketplace and
// added fetch lines: Orbyte puts the last good origin back and says so. Any
// other change of origin is yours, and is left alone.
func TestGuardRemotesUndoesAMarketplaceRewrite(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	claude := filepath.Join(dir, "claude")
	os.MkdirAll(filepath.Join(claude, "plugins"), 0o755)
	os.WriteFile(filepath.Join(claude, "plugins", "known_marketplaces.json"), []byte(`{
	  "kepler": {"source": {"source": "git", "url": "http://gitlab.infoedge.com/dev-tools-extensions/ai-skills-rules-agents/kepler.git"}},
	  "claude-plugins-official": {"source": {"source": "github", "repo": "anthropics/claude-plugins-official"}}}`), 0o644)
	t.Setenv("CLAUDE_CONFIG_DIR", claude)

	repo := filepath.Join(dir, "repo")
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	os.MkdirAll(repo, 0o755)
	git("init", "-q")
	good := "http://gitlab.infoedge.com/communicationsystem/communication-services.git"
	kepler := "http://gitlab.infoedge.com/dev-tools-extensions/ai-skills-rules-agents/kepler.git"
	git("remote", "add", "origin", kepler)
	git("config", "--add", "remote.origin.fetch", "+refs/heads/master:refs/remotes/origin/master")

	st, _ := store.OpenFile(filepath.Join(dir, "s.json"))
	now := time.Now()
	st.Create(ctx, domain.Session{ID: "old", Name: "Planner", RepoPath: repo, RemoteURL: good, CreatedAt: now.Add(-48 * time.Hour), Terminated: true})
	st.Create(ctx, domain.Session{ID: "a", Name: "Anvil", RepoPath: repo, RemoteURL: kepler, CreatedAt: now})
	m := Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}}

	m.GuardRemotes(ctx)
	if got := git("remote", "get-url", "origin"); got != good {
		t.Fatalf("origin %q, want %q", got, good)
	}
	if got := git("config", "--get-all", "remote.origin.fetch"); got != "+refs/heads/*:refs/remotes/origin/*" {
		t.Fatalf("fetch lines %q", got)
	}
	x, _ := st.Get(ctx, "a")
	if len(x.Events) == 0 || !strings.Contains(x.Events[len(x.Events)-1].Text, "Put repo's origin back") {
		t.Fatalf("events %+v", x.Events)
	}

	// Your own change to another repository's URL is not undone.
	mine := "http://gitlab.infoedge.com/communicationsystem/communication-services-v2.git"
	git("remote", "set-url", "origin", mine)
	m.GuardRemotes(ctx)
	if got := git("remote", "get-url", "origin"); got != mine {
		t.Fatalf("your change was undone: %q", got)
	}
}
