package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/config"
	"github.com/yashsrivastavv/orbyte/internal/notify"
	"github.com/yashsrivastavv/orbyte/internal/planner"
	"github.com/yashsrivastavv/orbyte/internal/repos"
)

// Automatic Jira intake (opt-in, Settings › Jira › Plan new tickets): every
// few minutes ORBYTE looks at the tickets your JQL matches. Each ticket that
// appeared since you turned it on is planned once:
//
//   - Core running: Core gets the ticket and plans it in the right repository
//     (it asks you when it cannot tell which).
//   - Core not running: when exactly one checkout on this computer is the
//     repository the ticket links to, ORBYTE starts the plan there itself;
//     otherwise it tells you the ticket needs a repository.
//
// Plans still wait for your approval before any agent starts.

// intakeState is kept in intake.json in the data dir.
type intakeState struct {
	// Baseline is set once the tickets present when intake was turned on
	// have been recorded; they are never planned automatically.
	Baseline bool                 `json:"baseline"`
	Seen     map[string]time.Time `json:"seen"`
}

type intake struct {
	mu   sync.Mutex
	last time.Time
}

// maxIntake bounds how many tickets one look plans.
const maxIntake = 3

func (s *Server) intakeTick(ctx context.Context) {
	st := s.Sessions.Settings
	if s.IntakePath == "" || st == nil || s.Plans == nil {
		return
	}
	s.intake.mu.Lock()
	defer s.intake.mu.Unlock()
	every := s.IntakeEvery
	if every <= 0 {
		every = 2 * time.Minute
	}
	if time.Since(s.intake.last) < every {
		return
	}
	s.intake.last = time.Now()
	state := s.loadIntake()
	if !st.JiraAutoPlan() {
		if state.Baseline { // turned off: turning it on again starts from then
			state.Baseline = false
			s.saveIntake(state)
		}
		return
	}
	t, err := s.tracker()
	if err != nil {
		return
	}
	issues, err := t.Search(ctx, st.Value("jira.jql", config.DefaultJQL), 50)
	if err != nil {
		s.Log.Warn("jira intake", "err", err)
		return
	}
	if state.Seen == nil {
		state.Seen = map[string]time.Time{}
	}
	if !state.Baseline {
		for _, is := range issues {
			state.Seen[is.Key] = time.Now()
		}
		state.Baseline = true
		s.saveIntake(state)
		s.Log.Info("jira intake on", "existing", len(issues))
		return
	}
	taken := s.missionKeys(ctx)
	n := 0
	for _, is := range issues {
		if _, seen := state.Seen[is.Key]; seen {
			continue
		}
		state.Seen[is.Key] = time.Now()
		if taken[is.Key] || is.StatusGroup == "done" {
			continue
		}
		if n == maxIntake {
			delete(state.Seen, is.Key) // next look
			continue
		}
		n++
		full, err := t.Get(ctx, is.Key)
		if err != nil {
			s.Log.Warn("jira intake: read ticket", "key", is.Key, "err", err)
			full = is
		}
		s.takeTicket(ctx, full.Key, full.Summary, full.TaskPrompt(""))
	}
	s.saveIntake(state)
}

// takeTicket hands one new ticket to Core, or plans it where it belongs.
func (s *Server) takeTicket(ctx context.Context, key, summary, ticket string) {
	known := s.Plans.KnownRepos(ctx)
	wanted := repos.Mentioned(ticket, s.Plans.CodeHosts()...)
	matches := repos.Matching(known, wanted)
	if _, ok := s.Sessions.ResidentCore(ctx); ok {
		msg := fmt.Sprintf("New Jira ticket %s: %s. Plan it with orbyte plan start --issue %s --repo <path>.", key, summary, key)
		if len(matches) == 1 {
			msg += " It links to " + matches[0].Remote + ", checked out at " + matches[0].Path + "."
		} else {
			msg += fmt.Sprintf(" Find its repository with orbyte repos --issue %s, and ask the user if none fits.", key)
		}
		s.feed.mu.Lock()
		s.feed.pending = append(s.feed.pending, msg)
		s.feed.mu.Unlock()
		s.Log.Info("jira intake: sent to Core", "key", key)
		return
	}
	if len(matches) == 1 {
		p, err := s.Plans.Start(ctx, planner.StartRequest{Key: key, RepoPath: matches[0].Path, Ticket: ticket})
		if err == nil {
			s.Log.Info("jira intake: planning", "key", p.Key, "repo", matches[0].Path)
			return
		}
		s.Log.Warn("jira intake: plan", "key", key, "err", err)
	}
	where := "it does not link to a repository"
	if len(wanted) > 0 {
		where = "no checkout of " + wanted[0].String() + " on this computer"
	}
	if s.Notifier != nil {
		s.Notifier.Send(ctx, notify.Note{Title: "New ticket " + key + " needs a repository",
			Body: summary + " (" + where + "). Start Core, or plan it from Import from Jira.", Tag: "inbox_tray"})
	}
	s.Log.Info("jira intake: needs a repository", "key", key, "reason", where)
}

// missionKeys are the tickets that already have a plan or an agent.
func (s *Server) missionKeys(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if plans, err := s.Sessions.Store.ListPlans(ctx); err == nil {
		for _, p := range plans {
			out[strings.ToUpper(p.Key)] = true
		}
	}
	if all, err := s.Sessions.Store.List(ctx); err == nil {
		for _, x := range all {
			if x.Mission != "" {
				out[strings.ToUpper(x.Mission)] = true
			}
		}
	}
	return out
}

func (s *Server) loadIntake() intakeState {
	var st intakeState
	raw, err := os.ReadFile(s.IntakePath)
	if err == nil {
		_ = json.Unmarshal(raw, &st)
	} else if !errors.Is(err, os.ErrNotExist) {
		s.Log.Warn("jira intake: read state", "err", err)
	}
	return st
}

func (s *Server) saveIntake(st intakeState) {
	// Keep the newest 2000 keys.
	if len(st.Seen) > 2000 {
		keys := make([]string, 0, len(st.Seen))
		for k := range st.Seen {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return st.Seen[keys[i]].After(st.Seen[keys[j]]) })
		for _, k := range keys[2000:] {
			delete(st.Seen, k)
		}
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.IntakePath), 0o700); err != nil {
		return
	}
	tmp := s.IntakePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, s.IntakePath)
	}
}

// CheckJira runs the automatic intake now (tests, and the Settings page
// after turning it on).
func (s *Server) CheckJira(ctx context.Context) {
	s.intake.mu.Lock()
	s.intake.last = time.Time{}
	s.intake.mu.Unlock()
	s.intakeTick(ctx)
}
