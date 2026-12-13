package observe

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/scm"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

// branchHost serves PRs by branch, by number and by commit.
type branchHost struct {
	fakeHost
	byBranch map[string]int
	prs      map[int]domain.PullRequest
	byCommit map[string][]int
	finds    []string
}

func (b *branchHost) FindPR(_ context.Context, _ scm.Repo, branch string) (domain.PullRequest, error) {
	b.finds = append(b.finds, branch)
	if n, ok := b.byBranch[branch]; ok {
		return b.prs[n], nil
	}
	return domain.PullRequest{}, scm.ErrNoPR
}
func (b *branchHost) Observe(_ context.Context, _ scm.Repo, n int) (domain.PullRequest, error) {
	return b.prs[n], nil
}
func (b *branchHost) PRsForCommit(_ context.Context, _ scm.Repo, sha string) ([]int, error) {
	return b.byCommit[sha], nil
}

type head struct {
	sha      string
	branches []string
	onBase   bool
}

func discoverSetup(t *testing.T, host *branchHost, h *head, s domain.Session) (*Observer, store.Store, *[]int) {
	t.Helper()
	ctx := context.Background()
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	s.ID, s.Name, s.Role, s.Runtime = "m-1", "Bolt", domain.RoleDev, "orbyte-m-1"
	s.Branch, s.Worktree, s.RemoteURL, s.Target = "orbyte/m-1", "/wt", "git@gitlab.acme.io:pay/api.git", "main"
	s.Activity = domain.ActivityIdle
	if err := st.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	var announced []int
	now := time.Unix(1_800_000_000, 0)
	o := &Observer{Store: st, Lifecycle: lifecycle.Manager{Store: st}, Router: scm.Router{Providers: []scm.Provider{host}},
		Sender: &fakeSender{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Head:   func(context.Context, string) (string, []string, error) { return h.sha, h.branches, nil },
		OnBase: func(context.Context, string, string) bool { return h.onBase },
		Now:    func() time.Time { now = now.Add(3 * time.Minute); return now },
		OnNewPR: func(_ context.Context, _ domain.Session, pr domain.PullRequest) {
			announced = append(announced, pr.Number)
		}}
	return o, st, &announced
}

// Core pushed the Dev's work to a branch of its own and opened the MR there:
// the Dev's card follows that MR.
func TestPROpenedFromAnotherBranchIsFound(t *testing.T) {
	ctx := context.Background()
	host := &branchHost{byBranch: map[string]int{"fix/ccs-error": 12},
		prs: map[int]domain.PullRequest{12: {Provider: "gitlab", Number: 12, State: domain.PROpen, HeadSHA: "c1", HeadBranch: "fix/ccs-error", BaseBranch: "main"}}}
	h := &head{sha: "c1", branches: []string{"fix/ccs-error"}}
	o, st, announced := discoverSetup(t, host, h, domain.Session{BaseCommit: "b0"})
	o.Tick(ctx)
	s, _ := st.Get(ctx, "m-1")
	if s.PR == nil || s.PR.Number != 12 || s.PushTo != "fix/ccs-error" || s.Status() != domain.StatusPROpen {
		t.Fatalf("MR on another branch not adopted: pr=%+v pushTo=%q status=%s", s.PR, s.PushTo, s.Status())
	}
	if len(*announced) != 1 {
		t.Fatalf("new MR should be announced once: %v", *announced)
	}
	o.Tick(ctx) // now followed by number on its branch
	if s, _ = st.Get(ctx, "m-1"); s.PR.Number != 12 || len(*announced) != 1 {
		t.Fatalf("after: %+v %v", s.PR, *announced)
	}
}

// An MR opened through the host's API with no local branch to point at is
// found by the commit it contains.
func TestPRFoundByCommit(t *testing.T) {
	ctx := context.Background()
	host := &branchHost{byCommit: map[string][]int{"c1": {5}},
		prs: map[int]domain.PullRequest{5: {Provider: "gitlab", Number: 5, State: domain.PROpen, HeadSHA: "c1", HeadBranch: "bolt-fix"}}}
	o, st, _ := discoverSetup(t, host, &head{sha: "c1"}, domain.Session{BaseCommit: "b0"})
	o.Tick(ctx)
	if s, _ := st.Get(ctx, "m-1"); s.PR == nil || s.PR.Number != 5 {
		t.Fatalf("MR not found by commit: %+v", s.PR)
	}
}

// No work of its own (still on the base commit, or only what main has):
// nothing is adopted, even if main's commits belong to other MRs.
func TestNoPRForWorkThatIsNotItsOwn(t *testing.T) {
	ctx := context.Background()
	host := &branchHost{byCommit: map[string][]int{"b0": {3}, "m9": {4}},
		prs: map[int]domain.PullRequest{3: {Number: 3, State: domain.PRMerged, HeadSHA: "b0"}, 4: {Number: 4, State: domain.PRMerged, HeadSHA: "m9"}}}
	h := &head{sha: "b0"}
	o, st, _ := discoverSetup(t, host, h, domain.Session{BaseCommit: "b0"})
	o.Tick(ctx)
	h.sha, h.onBase = "m9", true // it pulled main
	o.Tick(ctx)
	if s, _ := st.Get(ctx, "m-1"); s.PR != nil {
		t.Fatalf("adopted someone else's MR: %+v", s.PR)
	}
}

// After its MR was merged, the agent reverted the change and opened a new
// MR: the card leaves Done and follows the new one.
func TestNewPRAfterMergeIsFollowed(t *testing.T) {
	ctx := context.Background()
	merged := domain.PullRequest{Provider: "gitlab", Number: 7, State: domain.PRMerged, HeadSHA: "c1", HeadBranch: "orbyte/m-1", BaseBranch: "main"}
	host := &branchHost{byBranch: map[string]int{},
		prs: map[int]domain.PullRequest{7: merged, 9: {Provider: "gitlab", Number: 9, State: domain.PROpen, HeadSHA: "r1", HeadBranch: "revert-m-1", BaseBranch: "main"}}}
	h := &head{sha: "c1"}
	o, st, announced := discoverSetup(t, host, h, domain.Session{PR: &merged})
	o.Tick(ctx) // nothing new since the merge
	if s, _ := st.Get(ctx, "m-1"); s.Status() != domain.StatusMerged || len(host.finds) != 0 {
		t.Fatalf("status %s, finds %v", s.Status(), host.finds)
	}
	h.sha, h.branches = "r1", []string{"revert-m-1"}
	host.byBranch["revert-m-1"] = 9
	o.Tick(ctx)
	s, _ := st.Get(ctx, "m-1")
	if s.PR == nil || s.PR.Number != 9 || s.Status() != domain.StatusPROpen || s.PushTo != "revert-m-1" {
		t.Fatalf("revert MR not followed: %+v status %s", s.PR, s.Status())
	}
	if len(*announced) != 1 || (*announced)[0] != 9 {
		t.Fatalf("announced %v", *announced)
	}

	// A stopped agent's merged MR stays done.
	_, _ = st.Update(ctx, "m-1", func(x *domain.Session) error { x.PR, x.Terminated = &merged, true; return nil })
	host.finds = nil
	o.Tick(ctx)
	if len(host.finds) != 0 {
		t.Fatalf("a stopped agent should not be searched: %v", host.finds)
	}
}
