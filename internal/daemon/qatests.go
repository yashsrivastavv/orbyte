package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// withQATests adds QA's test commits to what QA sends its Dev: the tests QA
// wrote belong in the Dev's pull request, so the Dev is told to cherry-pick
// them (every worktree shares one repository) and push them with its work.
// Only commits the Dev's branch does not have yet are listed, so a second
// message from QA does not ask for the same tests again.
func (s *Server) withQATests(ctx context.Context, dev domain.Session, from, text string) string {
	qa, err := s.Sessions.Resolve(ctx, from)
	if err != nil || qa.Role != domain.RoleQA || qa.ReviewOf != dev.ID || qa.Worktree == "" || dev.Branch == "" {
		return text
	}
	cs, err := workspace.NotIn(ctx, qa.Worktree, dev.Branch)
	if err != nil || len(cs) == 0 {
		return text
	}
	return text + qaTestsNote(qa.Name, dev, cs)
}

func qaTestsNote(qa string, dev domain.Session, cs []workspace.Commit) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n%s committed tests for this change. Add them to your branch so they ship in your pull request:\n", qa)
	shas := make([]string, 0, len(cs))
	for _, c := range cs {
		fmt.Fprintf(&b, "  %s %s\n", short(c.SHA), c.Subject)
		shas = append(shas, c.SHA)
	}
	fmt.Fprintf(&b, "Run: git cherry-pick %s\n", strings.Join(shas, " "))
	b.WriteString("If one of these tests fails, fix the product code, not the test, unless the test itself is wrong (then say why). ")
	if dev.PR != nil {
		fmt.Fprintf(&b, "Then push with: orbyte pr open %s (it updates your pull request), so the tests and your fixes go there together.", dev.Name)
	} else {
		b.WriteString("Commit your fixes on top; the tests go out with your pull request.")
	}
	return b.String()
}

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
