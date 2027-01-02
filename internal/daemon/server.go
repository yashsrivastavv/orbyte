// Package daemon serves Orbyte's loopback HTTP API and runs the reaper loop.
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/yashsrivastavv/orbyte/internal/secrets"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/notify"
	"github.com/yashsrivastavv/orbyte/internal/observe"
	"github.com/yashsrivastavv/orbyte/internal/planner"
	"github.com/yashsrivastavv/orbyte/internal/repos"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/usage"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// Version is set at build time with -ldflags "-X .../daemon.Version=...".
var Version = "0.0.1-dev"

// SessionDTO is a session as the API returns it: facts plus derived fields.
type SessionDTO struct {
	domain.Session
	Status    domain.Status `json:"status"`
	Usage     domain.Usage  `json:"usage"`
	RoleLabel string        `json:"roleLabel"`
	Hands     string        `json:"hands"`
	Title     string        `json:"title"` // its task in a few words
	Attach    []string      `json:"attach,omitempty"`
	// Watch: why the PR cannot be watched, or what feedback is held back.
	Watch observe.Watch `json:"watch"`
	// With a sign-off waiting: the plan that carries on once you approve,
	// and what approving sends the work to by default.
	InPlan string   `json:"inPlan,omitempty"`
	Checks []string `json:"checks,omitempty"`
}

// Tracker is the issue-tracker port (Jira today).
type Tracker interface {
	Search(ctx context.Context, jql string, max int) ([]domain.Issue, error)
	Get(ctx context.Context, key string) (domain.Issue, error)
	Comment(ctx context.Context, key, text string) error
	Transition(ctx context.Context, key, to string) error
}

// Server wires the session manager to HTTP.
type Server struct {
	Sessions session.Manager
	Log      *slog.Logger
	// ReapEvery is how often runtimes are probed (default 5s).
	ReapEvery time.Duration

	// Observer polls PRs/MRs and CI; nil disables it. ObserveEvery defaults to 30s.
	Observer     *observe.Observer
	ObserveEvery time.Duration

	stats  statsCache
	terms  termWatch
	signed signedOut
	// resumed is what the pause checks did (see resume.go).
	resumed resumes
	// CodeHosts lists enabled code hosts for the UI ("github", "gitlab").
	CodeHosts []string
	// Shutdown, when set, stops the daemon (POST /api/v1/shutdown).
	Shutdown func()
	// Restart, when set, stops the daemon and starts it again in the same
	// process (POST /api/v1/restart), so it keeps its environment.
	Restart func()
	// JiraToken lets Settings test a Jira site and email without a restart.
	JiraToken string
	// Secrets keeps the tokens set in Settings (nil: not offered).
	Secrets *secrets.Store
	// Connections and StartedWith feed the Settings page.
	Connections Connections
	StartedWith map[string]string
	// UI serves the desktop interface at "/"; nil serves nothing.
	UI http.Handler

	// ClaudeDir is Claude Code's config dir (~/.claude); transcripts are only
	// read from inside it.
	ClaudeDir string
	// CodexDir is Codex's folder (~/.codex): its transcripts are read only
	// from inside it.
	CodexDir string

	feed   coreFeed
	chats  chatCache
	alerts alertFeed
	intake intake

	// PhoneDir holds the paired phones (phones.json); "" keeps none.
	PhoneDir  string
	phone     phoneAuth
	phoneMu   sync.Mutex
	phoneAddr string
	phoneUp   bool
	phoneErr  string
	// the listener's lifetime, so Settings can move it without a restart
	phoneCtx    context.Context
	phoneStatic http.Handler
	phoneStop   func()

	// Notifier sends desktop and phone notifications; nil sends none.
	Notifier *notify.Notifier
	// PhoneURL is the phone app's base URL, for links in notifications.
	PhoneURL string
	// IntakePath is where automatic Jira intake keeps the tickets it has
	// seen; "" turns intake off. IntakeEvery is how often it looks (2 min).
	IntakePath  string
	IntakeEvery time.Duration
	// JiraSyncPath is where two-way Jira sync keeps what it has passed on;
	// "" turns it off. JiraSyncEvery is how often it looks (1 min).
	JiraSyncPath  string
	JiraSyncEvery time.Duration
	jsync         jiraSync
	cards         jiraCards
	// In-app updates: UpdateDir holds downloads and the finishing script;
	// UpdateAPI overrides the GitHub API (tests); Exe overrides the running
	// binary's path (tests); DataDir is where the daemon log lives.
	UpdateDir string
	UpdateAPI string
	Exe       string
	DataDir   string
	upd       updates

	// Plans runs the Core planning flow; nil disables it.
	Plans *planner.Manager

	// AutoReview starts a Review agent when a Dev agent's PR/MR first appears.
	AutoReview bool
	// held: agents' questions waiting for Core before they alert you.
	held sync.Map
	// uiFocus: when the app last said its window is in front (time.Time).
	uiFocus atomic.Value
	// uiOpen: the agent the tray icon last asked the window to open (uiOpen).
	uiOpen atomic.Value
	// CoreLive types crew updates into Core's chat as they happen; Settings,
	// when set, takes its place. Off: they come with your next message.
	CoreLive bool
	// CoreBatch is how long crew updates gather before Core hears them
	// (0: 20 seconds). Updates that need someone go at once.
	CoreBatch time.Duration
	// AgentUpdates checks and installs Claude Code and Codex updates (set in tests).
	AgentUpdates []*claudeUpdater
	ccOnce       sync.Once
	icons        editorIcons

	Tracker     Tracker // nil when Jira is not configured
	TrackerErr  error   // why Tracker is nil
	DefaultJQL  string
	StartStatus string // optional Jira status to move a ticket to when Dev starts
}

func (s *Server) tracker() (Tracker, error) {
	if s.Tracker == nil {
		if s.TrackerErr != nil {
			return nil, s.TrackerErr
		}
		return nil, errors.New("jira is not configured")
	}
	return s.Tracker, nil
}

// OnNewPR runs once when a session's PR/MR first appears: it links the PR on
// Jira and, if enabled, starts a Review agent for Dev work.
func (s *Server) OnNewPR(ctx context.Context, x domain.Session, pr domain.PullRequest) {
	s.AnnouncePR(ctx, x, pr)
	if !s.autoReview() || x.Role != domain.RoleDev || s.Sessions.SignOffOn() {
		return // with sign-off on, Review starts when you approve
	}
	if st := s.Sessions.Settings; st != nil && st.Repo(x.RepoPath).SkipReview {
		return
	}
	if s.planOf(ctx, x.ID) != "" || s.hasChecker(ctx, x.ID, domain.RoleReview) {
		return // its plan starts Review, or a reviewer is already on it
	}
	rv, err := s.Sessions.Review(ctx, string(x.ID), "", "")
	if err != nil {
		s.Log.Warn("auto review", "session", x.ID, "err", err)
		return
	}
	s.Log.Info("auto review started", "reviewer", rv.Name, "of", x.Name)
}

// AnnouncePR puts the PR/MR link on the ticket's Orbyte card.
func (s *Server) AnnouncePR(ctx context.Context, x domain.Session, pr domain.PullRequest) {
	if s.Tracker == nil || x.Mission == "" {
		return
	}
	s.updateCard(ctx, x.Mission, prRef(pr)+" ready for review", func(c *cardState) {
		c.Status = "In review"
		c.PRText, c.PRURL = prText(pr), pr.URL
		if c.Agent == "" {
			c.Agent = x.Name + " (" + x.Role.Label() + " agent)"
		}
		if c.Branch == "" {
			c.Branch = x.RemoteBranch()
		}
	})
	if to := s.jiraStatusFor("jira.reviewStatus"); to != "" && x.Role == domain.RoleDev && s.jiraSyncOn() {
		if err := s.Tracker.Transition(ctx, x.Mission, to); err != nil {
			s.Log.Warn("jira transition", "issue", x.Mission, "to", to, "err", err)
		}
	}
}

// AnnounceStart starts the ticket's Orbyte card and moves the ticket, if you
// set a status for that. Failures are logged, never fatal.
func (s *Server) AnnounceStart(ctx context.Context, x domain.Session) {
	to := s.jiraStatusFor("jira.startStatus")
	if s.Tracker == nil || x.Mission == "" || x.Role != domain.RoleDev || to == "" && !s.jiraSyncOn() {
		return
	}
	if to != "" {
		if err := s.Tracker.Transition(ctx, x.Mission, to); err != nil {
			s.Log.Warn("jira transition", "issue", x.Mission, "err", err)
		}
	}
	s.updateCard(ctx, x.Mission, x.Name+" started", func(c *cardState) {
		c.Status = "In progress"
		c.Agent = x.Name + " (" + x.Role.Label() + " agent)"
		c.Branch = x.RemoteBranch()
		if x.PR != nil {
			c.PRText, c.PRURL = prText(*x.PR), x.PR.URL
		}
	})
}

// coreLive reports whether crew updates go into Core's chat as they happen.
func (s *Server) coreLive() bool {
	if st := s.Sessions.Settings; st != nil {
		return st.CoreLive()
	}
	return s.CoreLive
}

// autoReview reports whether a Review agent starts on new Dev PRs.
func (s *Server) autoReview() bool {
	if st := s.Sessions.Settings; st != nil {
		return st.AutoReview()
	}
	return s.AutoReview
}

func (s *Server) dto(x domain.Session) SessionDTO {
	d := SessionDTO{Session: x, Status: x.Status(), RoleLabel: x.Role.Label(), Hands: x.Hands(), Title: domain.TaskTitle(x.Prompt), Usage: x.TotalUsage()}
	d.Sent = nil // only for naming senders in the chat; not sent to the UI
	if x.SignOff != nil {
		d.InPlan, d.Checks = s.planOf(context.Background(), x.ID), s.defaultChecks(x)
	}
	if !x.Terminated && x.Runtime != "" {
		d.Attach = s.Sessions.Runtime.AttachArgv(x.Runtime)
	}
	if s.Observer != nil {
		d.Watch = s.Observer.Watch(x.ID)
	}
	return d
}

// HandoffDTO is a hand-off's answer: the QA or Review agent, and whether it
// was already on the work (asked to look again) rather than newly started.
type HandoffDTO struct {
	SessionDTO
	Reused bool `json:"reused,omitempty"`
}

type errorBody struct {
	Error string `json:"error"`
	// Set when a ticket links to another repository than the one chosen.
	Code    string   `json:"code,omitempty"`
	Wanted  []string `json:"wanted,omitempty"`
	Suggest []string `json:"suggest,omitempty"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	switch {
	case errors.Is(err, store.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, session.ErrAmbiguous), errors.Is(err, session.ErrDraft), errors.Is(err, session.ErrSameTicket):
		code = http.StatusConflict
	}
	var mm *repos.MismatchError
	if errors.As(err, &mm) {
		writeJSON(w, http.StatusConflict, errorBody{Error: err.Error(), Code: "repo_mismatch", Wanted: mm.Wanted, Suggest: mm.Suggest})
		return
	}
	writeJSON(w, code, errorBody{Error: err.Error()})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Handler returns the API routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok", "version": Version})
	})
	mux.HandleFunc("GET /api/v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		all, err := s.Sessions.Store.List(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		out := make([]SessionDTO, 0, len(all))
		for _, x := range all {
			out = append(out, s.dto(x))
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/v1/sessions/{ref}", func(w http.ResponseWriter, r *http.Request) {
		x, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("POST /api/v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Repo, Prompt, Role, Name, Mission, Issue, From, Model, Agent, Target string
			Force                                                                bool
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if key := strings.TrimSpace(req.Issue); key != "" {
			t, err := s.tracker()
			if err != nil {
				writeErr(w, err)
				return
			}
			issue, err := t.Get(r.Context(), key)
			if err != nil {
				writeErr(w, err)
				return
			}
			req.Prompt, req.Mission = issue.TaskPrompt(req.Prompt), issue.Key
			if !req.Force && s.Plans != nil && strings.TrimSpace(req.Repo) != "" {
				if top, err := workspace.RepoTop(r.Context(), req.Repo); err == nil {
					if err := repos.Check(r.Context(), issue.Key, req.Prompt, top, s.Plans.KnownRepos(r.Context()), s.Plans.CodeHosts()...); err != nil {
						writeErr(w, err)
						return
					}
				}
			}
		}
		if strings.TrimSpace(req.Prompt) == "" {
			writeErr(w, errors.New("a task or a Jira issue is required"))
			return
		}
		x, err := s.Sessions.Spawn(r.Context(), session.SpawnRequest{RepoPath: req.Repo, Prompt: req.Prompt, Role: req.Role, Name: req.Name, Mission: req.Mission, By: sender(req.From), Model: req.Model, Agent: req.Agent, Again: req.Force, Target: req.Target})
		if err != nil {
			writeErr(w, err)
			return
		}
		s.Log.Info("spawned", "id", x.ID, "name", x.Name, "role", x.Role, "mission", x.Mission, "worktree", x.Worktree)
		s.AnnounceStart(r.Context(), x)
		writeJSON(w, 201, s.dto(x))
	})
	mux.HandleFunc("PATCH /api/v1/sessions/{ref}", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Name string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.Rename(r.Context(), r.PathValue("ref"), req.Name)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/send", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Message, From string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		from := sender(req.From)
		msg, sent := req.Message, func() {}
		if to, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref")); err == nil {
			msg, sent = s.withCrewUpdates(r.Context(), to, from, req.Message)
			msg = s.withQATests(r.Context(), to, from, msg)
		}
		x, err := s.Sessions.SendLogged(r.Context(), r.PathValue("ref"), from, msg, req.Message)
		if err != nil {
			writeErr(w, err)
			return
		}
		sent()
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/model", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string
			Force bool
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.SetModel(r.Context(), r.PathValue("ref"), req.Model, req.Force)
		if errors.Is(err, session.ErrBusy) {
			writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	// Restart an agent's CLI in place, conversation kept.
	mux.HandleFunc("POST /api/v1/sessions/{ref}/restart", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Force bool }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.Restart(r.Context(), r.PathValue("ref"), req.Force)
		if errors.Is(err, session.ErrBusy) {
			writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/archive", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Archived bool }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.Archive(r.Context(), r.PathValue("ref"), req.Archived)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("DELETE /api/v1/sessions/{ref}", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ RemoveWorktree bool }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		res, err := s.Sessions.Delete(r.Context(), r.PathValue("ref"), req.RemoveWorktree)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, res)
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/keys", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Key string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.Keys(r.Context(), r.PathValue("ref"), req.Key)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	// The menu on an agent's screen right now, if any (what /model opens).
	mux.HandleFunc("GET /api/v1/sessions/{ref}/menu", func(w http.ResponseWriter, r *http.Request) {
		menu, err := s.Sessions.Menu(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"menu": menu})
	})
	// Answer the menu on an agent's screen: allow, always, deny, or an
	// option's number. Refused when no question is open, so a late click is
	// never typed into the agent's message box.
	mux.HandleFunc("POST /api/v1/sessions/{ref}/answer", func(w http.ResponseWriter, r *http.Request) {
		var req session.Reply
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.Reply(r.Context(), r.PathValue("ref"), req)
		if errors.Is(err, session.ErrNoMenu) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "session": s.dto(x)})
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/kill", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ RemoveWorktree bool }
		if r.ContentLength != 0 {
			if err := decode(r, &req); err != nil {
				writeErr(w, err)
				return
			}
		}
		res, err := s.Sessions.Kill(r.Context(), r.PathValue("ref"), req.RemoveWorktree)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"session": s.dto(res.Session), "worktreeRemoved": res.WorktreeRemoved, "note": res.WorktreeNote})
	})
	mux.HandleFunc("GET /api/v1/sessions/{ref}/pr/comments", func(w http.ResponseWriter, r *http.Request) {
		x, cs, err := s.Sessions.PRComments(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"session": s.dto(x), "comments": cs})
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/pr/comment", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			From, Path, Body string
			Line             int
			Summary          bool
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, note, err := s.Sessions.CommentPR(r.Context(), r.PathValue("ref"),
			session.CommentRequest{From: sender(req.From), Path: req.Path, Line: req.Line, Body: req.Body, Summary: req.Summary})
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"session": s.dto(x), "note": note})
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/pr", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Base, Title string
			Draft       bool
		}
		if r.ContentLength != 0 {
			if err := decode(r, &req); err != nil {
				writeErr(w, err)
				return
			}
		}
		before, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.OpenPR(r.Context(), string(before.ID), session.PROptions{Base: req.Base, Title: req.Title, Draft: req.Draft})
		if err != nil {
			writeErr(w, err)
			return
		}
		if before.PR == nil && x.PR != nil {
			s.OnNewPR(r.Context(), x, *x.PR)
		}
		s.Log.Info("pr opened", "session", x.ID, "name", x.Name, "url", x.PR.URL)
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("GET /api/v1/stats", s.handleStats)
	s.trayRoutes(mux)
	mux.HandleFunc("GET /api/v1/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"version": Version, "jira": s.Tracker != nil, "codeHosts": s.CodeHosts,
			"autoReview": s.autoReview(), "maxAgents": s.Sessions.MaxAgents(), "issues": s.connectionIssues(r.Context())})
	})
	mux.HandleFunc("GET /api/v1/sessions/{ref}/screen", func(w http.ResponseWriter, r *http.Request) {
		text, err := s.Sessions.Screen(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		suggested := s.Sessions.SuggestedDraft(r.Context(), r.PathValue("ref"))
		if suggested {
			// Nobody typed it: as plain text, Core took it for your words.
			text = tmux.ClearComposer(text)
		}
		writeJSON(w, 200, map[string]any{"screen": text, "suggested": suggested})
	})
	mux.HandleFunc("GET /api/v1/events", s.events)
	mux.HandleFunc("POST /api/v1/core", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Fresh bool } // fresh: forget the last Core's conversation
		if r.ContentLength != 0 {
			if err := decode(r, &req); err != nil {
				writeErr(w, err)
				return
			}
		}
		x, err := s.Sessions.StartCoreWith(r.Context(), req.Fresh)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("GET /api/v1/core", func(w http.ResponseWriter, r *http.Request) {
		x, ok := s.Sessions.ResidentCore(r.Context())
		if !ok {
			writeJSON(w, http.StatusNotFound, errorBody{Error: "Core is not running; start it with `orbyte core start`"})
			return
		}
		writeJSON(w, 200, s.dto(x))
	})
	mux.HandleFunc("POST /api/v1/restart", func(w http.ResponseWriter, r *http.Request) {
		if s.Restart == nil {
			writeErr(w, errors.New("restart is not available"))
			return
		}
		writeJSON(w, 200, map[string]string{"status": "restarting"})
		go s.Restart()
	})
	mux.HandleFunc("POST /api/v1/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if s.Shutdown == nil {
			writeErr(w, errors.New("shutdown is not available"))
			return
		}
		writeJSON(w, 200, map[string]string{"status": "stopping"})
		go s.Shutdown()
	})
	s.planRoutes(mux)
	s.settingsRoutes(mux)
	s.tokenRoutes(mux)
	s.chatRoutes(mux)
	s.signOffRoutes(mux)
	s.resumeRoutes(mux)
	s.focusRoutes(mux)
	s.updateRoutes(mux)
	s.usageRoutes(mux)
	s.imageRoutes(mux)
	s.draftImageRoutes(mux)
	s.claudeUpdateRoutes(mux)
	s.pickerRoutes(mux)
	s.editorRoutes(mux)
	s.approvalRoutes(mux)
	// Every PR/MR the crew opened, for the app's Pull requests page.
	mux.HandleFunc("GET /api/v1/prs", s.phonePRs)
	s.phoneRoutes(mux)
	if s.UI != nil {
		mux.Handle("GET /", s.UI)
	}
	mux.HandleFunc("POST /api/v1/sessions/{ref}/handoff", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Role, Name, Instructions string
			New                      bool // start another agent even if one is on it
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		role, err := domain.ParseRole(req.Role)
		if err != nil {
			writeErr(w, err)
			return
		}
		x, reused, err := s.Sessions.HandOver(r.Context(), r.PathValue("ref"), role, req.Name, req.Instructions, req.New)
		if err != nil {
			writeErr(w, err)
			return
		}
		if reused {
			s.Log.Info("hand-off reused", "agent", x.Name, "role", x.Role, "of", x.ReviewOf)
			writeJSON(w, 200, HandoffDTO{SessionDTO: s.dto(x), Reused: true})
			return
		}
		s.Log.Info("hand-off started", "agent", x.Name, "role", x.Role, "of", x.ReviewOf)
		writeJSON(w, 201, HandoffDTO{SessionDTO: s.dto(x)})
	})
	mux.HandleFunc("POST /api/v1/sessions/{ref}/review", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Name, Instructions string }
		if r.ContentLength != 0 {
			if err := decode(r, &req); err != nil {
				writeErr(w, err)
				return
			}
		}
		x, err := s.Sessions.Review(r.Context(), r.PathValue("ref"), req.Name, req.Instructions)
		if err != nil {
			writeErr(w, err)
			return
		}
		s.Log.Info("review started", "reviewer", x.Name, "of", x.ReviewOf)
		writeJSON(w, 201, s.dto(x))
	})
	mux.HandleFunc("GET /api/v1/jira/issues", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.tracker()
		if err != nil {
			writeErr(w, err)
			return
		}
		jql := r.URL.Query().Get("jql")
		if jql == "" {
			jql = s.DefaultJQL
		}
		issues, err := t.Search(r.Context(), jql, 50)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, errorBody{Error: err.Error()})
			return
		}
		if issues == nil {
			issues = []domain.Issue{} // an empty list, not null
		}
		writeJSON(w, 200, map[string]any{"jql": jql, "issues": issues})
	})
	mux.HandleFunc("POST /api/v1/hooks", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SessionID, Agent, Event, TranscriptPath string
			Detail                                  claudecode.HookDetail
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		root := s.ClaudeDir
		if req.Agent == "codex" {
			root = s.CodexDir
		}
		if req.TranscriptPath != "" && root != "" {
			if abs, err := usage.Inside(root, req.TranscriptPath); err == nil {
				_ = s.Sessions.Lifecycle.SetTranscript(r.Context(), domain.SessionID(req.SessionID), abs)
			}
		}
		if req.Event == "stop-failure" {
			s.turnFailed(r.Context(), domain.SessionID(req.SessionID), req.Detail)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		a, attention, ok := claudecode.Interpret(req.Event, req.Detail)
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		id := domain.SessionID(req.SessionID)
		if _, err := s.Sessions.Lifecycle.ApplyHook(r.Context(), id, a, attention); err != nil {
			writeErr(w, err)
			return
		}
		if req.Event == "session-end" && (req.Detail.Reason == "prompt_input_exit" || req.Detail.Reason == "logout") {
			s.Sessions.Lifecycle.Quit(r.Context(), id)
		}
		if a == domain.ActivityBlocked {
			// Read the menu once Claude has drawn it, so the buttons match it.
			go func() {
				for _, d := range []time.Duration{350 * time.Millisecond, time.Second} {
					time.Sleep(d)
					if cur, err := s.Sessions.Store.Get(context.Background(), id); err == nil {
						s.Sessions.WatchMenu(context.Background(), cur)
						if cur.Menu != nil {
							return
						}
					}
				}
			}()
		}
		if req.TranscriptPath != "" && root != "" && (req.Event == "stop" || req.Event == "session-end") {
			if u, err := usage.ReadTranscript(root, req.TranscriptPath); err == nil {
				_ = s.Sessions.Lifecycle.ApplyUsage(r.Context(), id, req.TranscriptPath, u)
			} else {
				s.Log.Debug("usage", "session", id, "err", err)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// Reap probes every live runtime once.
func (s *Server) Reap(ctx context.Context) {
	all, err := s.Sessions.Store.List(ctx)
	if err != nil {
		s.Log.Warn("reaper: list", "err", err)
		return
	}
	now := time.Now()
	s.resumed.mu.Lock()
	first := !s.resumed.began
	s.resumed.began = true
	s.resumed.mu.Unlock()
	for _, x := range all {
		s.Sessions.Probe(ctx, x)
	}
	if first {
		s.reopenCutOff(ctx, now, s.lastAlive())
	}
	s.markAlive(time.Now())
	if s.Plans != nil {
		s.Plans.Advance(ctx)
	}
	if all, err := s.Sessions.Store.List(ctx); err == nil {
		s.checkPaused(ctx, all, time.Now())
		s.checkSignedOut(ctx, all)
		s.signOffs(ctx, all)
		s.reReview(ctx, all)
	}
	s.feedCore(ctx)
	if all, err := s.Sessions.Store.List(ctx); err == nil {
		s.alert(ctx, all)
	}
}

// Run listens on addr (loopback only) until ctx is cancelled.
func (s *Server) Run(ctx context.Context, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("the daemon only listens on a loopback address")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: guard(s.Handler()), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if u := s.agentUpdater("claude"); u != nil {
			v, _ := u.installed(ctx)
			claudecode.NoStopFailure.Store(newerVersion(claudecode.StopFailureSince, v))
		}
	}()
	go s.updateLoop(ctx)
	go s.wrapUpLoop(ctx)
	go s.termLoop(ctx)
	every := s.ReapEvery
	if every <= 0 {
		every = 5 * time.Second
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		s.Reap(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.Reap(ctx)
			}
		}
	}()
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.intakeTick(ctx)
				s.jiraSyncTick(ctx)
				s.Sessions.GuardRemotes(ctx)
				s.Sessions.HarvestApprovals(ctx)
			}
		}
	}()
	if s.Observer != nil {
		obsEvery := s.ObserveEvery
		if obsEvery <= 0 {
			obsEvery = 30 * time.Second
		}
		go func() {
			t := time.NewTicker(obsEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.Observer.Tick(ctx)
				}
			}
		}()
	}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()
	s.Log.Info("Orbyte daemon listening", "addr", addr, "version", Version)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// events streams the session list as server-sent events whenever it changes.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	var last, lastPlans []byte
	lastOpen, _ := s.uiOpen.Load().(uiOpen) // only what is asked for from now on
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		all, err := s.Sessions.Store.List(r.Context())
		if err == nil {
			out := make([]SessionDTO, 0, len(all))
			for _, x := range all {
				out = append(out, s.dto(x))
			}
			raw, _ := json.Marshal(out)
			if !bytes.Equal(raw, last) {
				last = raw
				fmt.Fprintf(w, "event: sessions\ndata: %s\n\n", raw)
				fl.Flush()
			}
		}
		if o, _ := s.uiOpen.Load().(uiOpen); o != lastOpen {
			lastOpen = o
			raw, _ := json.Marshal(o)
			fmt.Fprintf(w, "event: show-agent\ndata: %s\n\n", raw)
			fl.Flush()
		}
		if plans, err := s.Sessions.Store.ListPlans(r.Context()); err == nil {
			raw, _ := json.Marshal(plans)
			if !bytes.Equal(raw, lastPlans) {
				lastPlans = raw
				fmt.Fprintf(w, "event: plans\ndata: %s\n\n", raw)
				fl.Flush()
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

// sender names who a message is from: an agent name sent by the CLI when it
// runs inside a crew session, otherwise the user.
func sender(from string) string {
	from = strings.TrimSpace(from)
	if from == "" || len(from) > 32 {
		return "You"
	}
	return from
}
