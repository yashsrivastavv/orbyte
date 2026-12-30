package daemon

import (
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/usage"
)

// UsageGroup is the spend of one agent, project, role, model, mission or day.
type UsageGroup struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Role     string  `json:"role,omitempty"`
	Project  string  `json:"project,omitempty"`
	Mission  string  `json:"mission,omitempty"`
	Tokens   int64   `json:"tokens"`
	CostUSD  float64 `json:"costUsd"`
	Messages int     `json:"messages"`
}

// UsageReport is GET /api/v1/usage: what the crew used over the last days.
type UsageReport struct {
	Days      int          `json:"days"`
	From      string       `json:"from"`
	To        string       `json:"to"`
	Tokens    int64        `json:"tokens"`
	CostUSD   float64      `json:"costUsd"`
	Messages  int          `json:"messages"`
	Agents    int          `json:"agents"`
	Unpriced  int          `json:"unpriced"`
	Estimated bool         `json:"estimated,omitempty"` // some of the cost is (usage.Complete)
	ByDay     []UsageGroup `json:"byDay"`
	ByAgent   []UsageGroup `json:"byAgent"`
	ByProject []UsageGroup `json:"byProject"`
	ByRole    []UsageGroup `json:"byRole"`
	ByModel   []UsageGroup `json:"byModel"`
	ByMission []UsageGroup `json:"byMission"`
}

// usageReport adds up the usage of every agent over the last `days` days.
// Usage recorded before Orbyte kept daily figures counts on the agent's last
// active day, with an estimated cost.
func usageReport(sessions []domain.Session, days int, now time.Time) UsageReport {
	to := now.Local()
	from := to.AddDate(0, 0, -(days - 1))
	fromKey, toKey := from.Format("2006-01-02"), to.Format("2006-01-02")
	r := UsageReport{Days: days, From: fromKey, To: toKey}
	byDay := map[string]*UsageGroup{}
	for d := from; d.Format("2006-01-02") <= toKey; d = d.AddDate(0, 0, 1) {
		k := d.Format("2006-01-02")
		byDay[k] = &UsageGroup{Key: k, Label: d.Format("2 Jan")}
	}
	groups := map[string]map[string]*UsageGroup{"agent": {}, "project": {}, "role": {}, "model": {}, "mission": {}}
	bump := func(kind, key, label string, sp domain.Spend, fill func(*UsageGroup)) *UsageGroup {
		if key == "" {
			return nil
		}
		g := groups[kind][key]
		if g == nil {
			g = &UsageGroup{Key: key, Label: label}
			if fill != nil {
				fill(g)
			}
			groups[kind][key] = g
		}
		g.Tokens += sp.Tokens
		g.CostUSD += sp.CostUSD
		g.Messages += sp.Messages
		return g
	}
	for _, s := range sessions {
		day := s.ActivityAt
		if day.IsZero() {
			day = s.CreatedAt
		}
		u, estimated := domain.Usage{}, false
		for _, t := range s.Transcripts {
			t, e := usage.Complete(t, day.Local().Format("2006-01-02"))
			u = u.Add(t)
			estimated = estimated || e
		}
		if u.Messages == 0 {
			continue
		}
		project := filepath.Base(s.RepoPath)
		if s.RepoPath == "" {
			project = ""
		}
		var spent domain.Spend
		if len(u.Days) > 0 {
			for day, sp := range u.Days {
				if day < fromKey || day > toKey {
					continue
				}
				spent = spent.Plus(sp)
				if g := byDay[day]; g != nil {
					g.Tokens += sp.Tokens
					g.CostUSD += sp.CostUSD
					g.Messages += sp.Messages
				}
			}
			// Models: scale each model's share to the window.
			total := domain.Spend{}
			for _, sp := range u.ByModel {
				total = total.Plus(sp)
			}
			for m, sp := range u.ByModel {
				if total.Tokens > 0 && spent.Tokens > 0 {
					f := float64(spent.Tokens) / float64(total.Tokens)
					bump("model", m, m, domain.Spend{Tokens: int64(float64(sp.Tokens) * f), CostUSD: sp.CostUSD * f, Messages: int(float64(sp.Messages)*f + 0.5)}, nil)
				}
			}
		}
		if spent.Messages == 0 && spent.Tokens == 0 {
			continue
		}
		r.Agents++
		r.Tokens += spent.Tokens
		r.CostUSD += spent.CostUSD
		r.Messages += spent.Messages
		r.Unpriced += u.Unpriced
		r.Estimated = r.Estimated || estimated
		bump("agent", string(s.ID), s.Name, spent, func(g *UsageGroup) {
			g.Role, g.Project, g.Mission = s.Role.Label(), project, s.Mission
		})
		bump("project", project, project, spent, nil)
		bump("role", s.Role.Label(), s.Role.Label(), spent, nil)
		bump("mission", s.Mission, s.Mission, spent, func(g *UsageGroup) { g.Project = project })
	}
	list := func(m map[string]*UsageGroup) []UsageGroup {
		out := make([]UsageGroup, 0, len(m))
		for _, g := range m {
			out = append(out, *g)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].CostUSD != out[j].CostUSD {
				return out[i].CostUSD > out[j].CostUSD
			}
			return out[i].Tokens > out[j].Tokens
		})
		return out
	}
	r.ByAgent, r.ByProject, r.ByRole = list(groups["agent"]), list(groups["project"]), list(groups["role"])
	r.ByModel, r.ByMission = list(groups["model"]), list(groups["mission"])
	for d := from; d.Format("2006-01-02") <= toKey; d = d.AddDate(0, 0, 1) {
		r.ByDay = append(r.ByDay, *byDay[d.Format("2006-01-02")])
	}
	return r
}

func (s *Server) usageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/usage", func(w http.ResponseWriter, r *http.Request) {
		days, _ := strconv.Atoi(r.URL.Query().Get("days"))
		if days <= 0 || days > 365 {
			days = 30
		}
		all, err := s.Sessions.Store.List(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, usageReport(all, days, time.Now()))
	})
}
