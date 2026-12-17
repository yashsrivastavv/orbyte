package daemon

import (
	"github.com/yashsrivastavv/orbyte/internal/agent/term"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/yashsrivastavv/orbyte/internal/chatlog"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/usage"
)

// chatCache keeps one incremental transcript reader per agent.
type chatCache struct {
	mu   sync.Mutex
	logs map[domain.SessionID]*chatlog.Log
}

func (c *chatCache) get(id domain.SessionID) *chatlog.Log {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.logs == nil {
		c.logs = map[domain.SessionID]*chatlog.Log{}
	}
	l, ok := c.logs[id]
	if !ok {
		l = &chatlog.Log{}
		c.logs[id] = l
	}
	return l
}

// ChatDTO is an agent's conversation for the Chat view.
type ChatDTO struct {
	Rev   int64          `json:"rev"`
	Same  bool           `json:"same,omitempty"` // nothing new since the rev asked for
	Items []chatlog.Item `json:"items"`
	More  bool           `json:"more,omitempty"` // older items were left out
	// Note explains an empty conversation.
	Note string `json:"note,omitempty"`
}

const chatItems = 400

// transcriptFor is the transcript behind an agent's Chat view: the one its
// hooks reported, else the newest one Claude Code wrote for its folder.
func (s *Server) transcriptFor(x domain.Session) string {
	if x.IsCodex() {
		if s.CodexDir == "" || x.Transcript == "" {
			return ""
		}
		abs, _ := usage.Inside(s.CodexDir, x.Transcript)
		return abs
	}
	if s.ClaudeDir == "" {
		return ""
	}
	if x.Transcript != "" {
		if abs, err := usage.Inside(s.ClaudeDir, x.Transcript); err == nil {
			return abs
		}
	}
	if x.Worktree == "" {
		return ""
	}
	dirs := []string{x.Worktree}
	if real, err := filepath.EvalSymlinks(x.Worktree); err == nil && real != x.Worktree {
		dirs = append(dirs, real)
	}
	for _, d := range dirs {
		if p := usage.Latest(usage.ProjectDir(s.ClaudeDir, d)); p != "" {
			if abs, err := usage.Inside(s.ClaudeDir, p); err == nil {
				return abs
			}
		}
	}
	return ""
}

func (s *Server) chatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/sessions/{ref}/chat", func(w http.ResponseWriter, r *http.Request) {
		x, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		path := s.transcriptFor(x)
		if spec, ok := term.For(x.Agent); ok {
			writeJSON(w, 200, ChatDTO{Items: []chatlog.Item{}, Note: spec.Label + " keeps no conversation Orbyte can read: follow it in the Terminal tab."})
			return
		}
		if path == "" {
			writeJSON(w, 200, ChatDTO{Items: []chatlog.Item{}, Note: "No conversation yet: it appears here once the agent has started."})
			return
		}
		l := s.chats.get(x.ID)
		if err := l.Update(path); err != nil {
			writeJSON(w, 200, ChatDTO{Items: []chatlog.Item{}, Note: "Could not read the conversation: " + err.Error()})
			return
		}
		if rev, err := strconv.ParseInt(r.URL.Query().Get("rev"), 10, 64); err == nil && rev == l.Rev() {
			writeJSON(w, 200, ChatDTO{Rev: rev, Same: true, Items: []chatlog.Item{}})
			return
		}
		items, rev, more := l.Snapshot(chatItems)
		senders(items, x)
		writeJSON(w, 200, ChatDTO{Rev: rev, Items: items, More: more})
	})
}

// senders labels each message with who sent it, from the agent's history:
// you, Orbyte (CI, reviews, conflicts) or another agent. Tool calls show
// paths relative to the agent's folder.
func senders(items []chatlog.Item, x domain.Session) {
	byText := map[string]string{}
	startedBy := "Orbyte"
	for _, sb := range x.Sent {
		byText[sb.Key] = sb.From
	}
	for _, e := range x.Events {
		if e.Kind == "spawn" && e.From != "" {
			startedBy = e.From
		}
		if e.Text != "" && e.From != "" && e.Kind == "message" {
			if _, ok := byText[chatKey(e.Text)]; !ok {
				byText[chatKey(e.Text)] = e.From
			}
		}
	}
	for i := range items {
		it := &items[i]
		if it.Kind == "tool" && x.Worktree != "" {
			// Files are shown relative to the agent's folder.
			it.Input = strings.ReplaceAll(it.Input, strings.TrimRight(x.Worktree, "/")+"/", "")
		}
		if it.Kind != "user" {
			continue
		}
		key := chatKey(it.Text)
		live := strings.HasPrefix(strings.ToLower(it.Text), "orbyte update") // older versions wrote "ORBYTE update"
		if x.Role == domain.RoleCore {
			// Crew updates sent along: shown as one line, not as your words.
			it.Updates, it.Text = SplitCrewUpdates(it.Text)
		}
		switch {
		case it.Task:
			it.From = startedBy
		case live:
			it.From = "Orbyte"
		case byText[key] != "":
			it.From = byText[key]
		default:
			// Not sent through Orbyte: typed in the agent's own terminal.
			it.From = "Terminal"
		}
	}
}

func chatKey(s string) string { return domain.SentKey(s) }
