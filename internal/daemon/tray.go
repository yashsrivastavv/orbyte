package daemon

import (
	"net/http"
	"runtime"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

// TrayView is what the desktop apps show in the menu bar or system tray:
// the crew at a glance, without the size of the full session list.
type TrayView struct {
	Version string     `json:"version"`
	OS      string     `json:"os"`      // where the agents run: linux inside WSL
	Running int        `json:"running"` // agents, Core not counted
	Working int        `json:"working"` // of those (and Core), working right now
	Needs   []TrayItem `json:"needs"`   // what waits on you, newest question last
	Focused bool       `json:"focused"` // the app's window is in front
}

// TrayItem is one agent waiting on you.
type TrayItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Text string `json:"text"`
}

// uiOpen asks the app's window to show an agent. At tells two requests for
// the same one apart.
type uiOpen struct {
	ID string `json:"id"`
	At int64  `json:"at"`
}

func (s *Server) trayRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/ui/open", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.Resolve(r.Context(), req.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		s.uiOpen.Store(uiOpen{ID: string(x.ID), At: time.Now().UnixNano()})
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/v1/tray", func(w http.ResponseWriter, r *http.Request) {
		all, err := s.Sessions.Store.List(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		v := trayView(all)
		v.Focused = s.focused(time.Now())
		writeJSON(w, 200, v)
	})
}

func trayView(all []domain.Session) TrayView {
	v := TrayView{Version: Version, OS: runtime.GOOS, Needs: []TrayItem{}}
	for _, x := range all {
		if x.Terminated || x.Archived {
			continue
		}
		if x.Role != domain.RoleCore {
			v.Running++
		}
		text := ""
		switch x.Status() {
		case domain.StatusWorking:
			v.Working++
		case domain.StatusNeedsInput:
			text = "needs your answer"
			if q := x.Asking; q != nil {
				text = q.Question
			} else if q := x.Menu; q != nil && q.Body == "" {
				text = q.Question
			} else if x.Attention != "" {
				text = x.Attention
			}
		case domain.StatusSignOff:
			text = "finished: review its changes"
		case domain.StatusPRReady:
			text = "ready to merge"
		}
		if text != "" {
			if r := []rune(text); len(r) > 80 {
				text = string(r[:79]) + "…"
			}
			v.Needs = append(v.Needs, TrayItem{ID: string(x.ID), Name: x.Name, Text: text})
		}
	}
	return v
}
