// Package limits reads how much of their plan's usage limits the agents have
// used: the 5-hour and weekly windows of a Claude or ChatGPT subscription.
//
// Claude Code gives these numbers to its status line command on each update
// (rate_limits in its JSON, for Pro and Max plans); Orbyte's agents run
// `orbyte statusline`, which saves them with Save. Codex writes them into its
// own session files (rate_limits on token_count events), which Codex reads.
// No account tokens are read or used.
package limits

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Window is one usage window.
type Window struct {
	UsedPercent float64   `json:"usedPercent"`
	ResetsAt    time.Time `json:"resetsAt,omitempty"`
	Minutes     int       `json:"minutes,omitempty"`
}

// Limits is one agent's windows, as last reported.
type Limits struct {
	Agent    string    `json:"agent"` // claude, codex
	FiveHour *Window   `json:"fiveHour,omitempty"`
	Week     *Window   `json:"week,omitempty"`
	At       time.Time `json:"at"` // when the agent reported them
}

// live drops windows that have reset since they were reported: their
// percentage no longer holds.
func (l *Limits) live(now time.Time) *Limits {
	if l == nil {
		return nil
	}
	keep := func(w *Window) *Window {
		if w == nil || (!w.ResetsAt.IsZero() && !w.ResetsAt.After(now)) {
			return nil
		}
		return w
	}
	l.FiveHour, l.Week = keep(l.FiveHour), keep(l.Week)
	if l.FiveHour == nil && l.Week == nil {
		return nil
	}
	return l
}

// epoch reads a time given as Unix seconds or an RFC 3339 string.
func epoch(v any) time.Time {
	switch t := v.(type) {
	case float64:
		if t > 1e12 { // milliseconds
			return time.UnixMilli(int64(t))
		}
		return time.Unix(int64(t), 0)
	case string:
		if p, err := time.Parse(time.RFC3339, t); err == nil {
			return p
		}
	}
	return time.Time{}
}

func window(m map[string]any, pct string, minutes int) *Window {
	if m == nil {
		return nil
	}
	p, ok := m[pct].(float64)
	if !ok {
		return nil
	}
	w := &Window{UsedPercent: p, ResetsAt: epoch(m["resets_at"]), Minutes: minutes}
	if n, ok := m["window_minutes"].(float64); ok && n > 0 {
		w.Minutes = int(n)
	}
	return w
}

func obj(m map[string]any, k string) map[string]any {
	v, _ := m[k].(map[string]any)
	return v
}

const claudeFile = "claude-limits.json"

// FromStatusLine reads the windows from Claude Code's status line JSON; nil
// when it has none (an API key or a company gateway, or before the first
// reply of a session).
func FromStatusLine(raw []byte, now time.Time) *Limits {
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	rl := obj(in, "rate_limits")
	if rl == nil {
		return nil
	}
	l := &Limits{Agent: "claude", At: now,
		FiveHour: window(obj(rl, "five_hour"), "used_percentage", 300),
		Week:     window(obj(rl, "seven_day"), "used_percentage", 7*24*60)}
	if l.FiveHour == nil && l.Week == nil {
		return nil
	}
	return l
}

// Save keeps what Claude Code last reported, in dir.
func Save(dir string, l *Limits) error {
	if l == nil {
		return nil
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".claude-limits-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	tmp.Close()
	return os.Rename(tmp.Name(), filepath.Join(dir, claudeFile))
}

// Claude is what Claude Code last reported, nil when nothing still holds.
func Claude(dir string, now time.Time) *Limits {
	b, err := os.ReadFile(filepath.Join(dir, claudeFile))
	if err != nil {
		return nil
	}
	var l Limits
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	return l.live(now)
}

// CodexHome is where Codex keeps its files: $CODEX_HOME or ~/.codex.
func CodexHome() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// Codex reads the newest rate limits Codex wrote into its session files, from
// the most recently changed sessions.
func Codex(home string, now time.Time) *Limits {
	var files []string
	_ = filepath.WalkDir(filepath.Join(home, "sessions"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			files = append(files, p)
		}
		return nil
	})
	type f struct {
		path string
		mod  time.Time
	}
	var fs []f
	for _, p := range files {
		if fi, err := os.Stat(p); err == nil && now.Sub(fi.ModTime()) < 8*24*time.Hour {
			fs = append(fs, f{p, fi.ModTime()})
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].mod.After(fs[j].mod) })
	if len(fs) > 5 {
		fs = fs[:5]
	}
	var best *Limits
	for _, x := range fs {
		l := codexFile(x.path)
		if l != nil && l.At.IsZero() {
			l.At = x.mod
		}
		if l != nil && (best == nil || l.At.After(best.At)) {
			best = l
		}
	}
	return best.live(now)
}

// codexFile is the last rate_limits sample in one Codex session file.
func codexFile(path string) *Limits {
	fh, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 0, 64*1024), 8<<20)
	var last *Limits
	for sc.Scan() {
		line := sc.Bytes()
		if !strings.Contains(string(line), `"rate_limits"`) {
			continue
		}
		var e map[string]any
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		p := obj(e, "payload")
		rl := obj(p, "rate_limits")
		if rl == nil {
			continue
		}
		at := epoch(e["timestamp"])
		l := &Limits{Agent: "codex", At: at,
			FiveHour: window(obj(rl, "primary"), "used_percent", 300),
			Week:     window(obj(rl, "secondary"), "used_percent", 7*24*60)}
		// Codex names its windows by length; put each where it belongs.
		if l.FiveHour != nil && l.FiveHour.Minutes >= 24*60 && l.Week == nil {
			l.Week, l.FiveHour = l.FiveHour, nil
		}
		if l.FiveHour != nil || l.Week != nil {
			last = l
		}
	}
	return last
}

const seenFile = "claude-statusline.json"

// Seen records that Claude Code ran Orbyte's status line, and whether it
// reported plan limits, so the app can say why a meter is missing.
type Seen struct {
	At        time.Time `json:"at"`
	HasLimits bool      `json:"hasLimits"`
}

// MarkSeen notes one run of the status line.
func MarkSeen(dir string, hasLimits bool, now time.Time) {
	b, _ := json.Marshal(Seen{At: now, HasLimits: hasLimits})
	if os.MkdirAll(dir, 0o700) == nil {
		tmp := filepath.Join(dir, "."+seenFile)
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, filepath.Join(dir, seenFile))
		}
	}
}

// LastSeen is the last run of the status line, nil if it never ran.
func LastSeen(dir string) *Seen {
	b, err := os.ReadFile(filepath.Join(dir, seenFile))
	if err != nil {
		return nil
	}
	var s Seen
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	return &s
}
