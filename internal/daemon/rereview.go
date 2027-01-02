package daemon

import (
	"context"
	"fmt"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// reReview sends a Dev agent's PR back to its Review agent once the Dev has
// pushed new commits and finished its turn: the reaction Core used to do by
// hand after a crew update. One look per new head commit; nothing happens
// while either of them is busy.
func (s *Server) reReview(ctx context.Context, all []domain.Session) {
	if s.Sessions.SignOffOn() {
		return // you approve each round; approving asks the reviewer to look again
	}
	for _, dev := range all {
		if dev.Role != domain.RoleDev || dev.Terminated || dev.Archived || dev.PR == nil ||
			dev.PR.State != domain.PROpen || dev.PR.HeadSHA == "" {
			continue
		}
		var reviewer *domain.Session
		for i := range all {
			r := &all[i]
			if r.Role == domain.RoleReview && r.ReviewOf == dev.ID && !r.Terminated && !r.Archived && r.Activity != domain.ActivityExited {
				reviewer = r
			}
		}
		if reviewer == nil || dev.ReviewedHead == dev.PR.HeadSHA {
			continue
		}
		if dev.ReviewedHead == "" {
			// First sight: what is there now is what the reviewer looks at.
			s.setReviewedHead(ctx, dev.ID, dev.PR.HeadSHA)
			continue
		}
		if dev.Activity != domain.ActivityIdle || reviewer.Activity == domain.ActivityActive || reviewer.Activity == domain.ActivityPaused ||
			reviewer.Activity.NeedsInput() || reviewer.Asking != nil {
			continue // wait until both have finished their turns
		}
		head := dev.PR.HeadSHA
		if len(head) > 7 {
			head = head[:7]
		}
		extra := fmt.Sprintf("%s pushed new commits (now at %s). Check that your earlier findings are fixed, and look for anything new.", dev.Name, head)
		if _, _, err := s.Sessions.HandOver(ctx, string(dev.ID), domain.RoleReview, "", extra, false); err != nil {
			s.Log.Warn("re-review", "dev", dev.Name, "err", err)
			continue
		}
		s.setReviewedHead(ctx, dev.ID, dev.PR.HeadSHA)
		s.Log.Info("re-review requested", "reviewer", reviewer.Name, "of", dev.Name, "head", head)
	}
}

func (s *Server) setReviewedHead(ctx context.Context, id domain.SessionID, sha string) {
	_, _ = s.Sessions.Store.Update(ctx, id, func(x *domain.Session) error {
		x.ReviewedHead = sha
		return nil
	})
}
