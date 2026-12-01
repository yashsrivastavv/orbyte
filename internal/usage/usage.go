// Package usage reads token counts from Claude Code transcripts (JSONL files
// under ~/.claude/projects).
package usage

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

type line struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Message   *struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			Input      int64 `json:"input_tokens"`
			Output     int64 `json:"output_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// Parse sums usage over assistant messages. A message split into several
// lines (one per content block) repeats the same id and usage, so each id is
// counted once, using its last line.
func Parse(r io.Reader) (domain.Usage, error) {
	type counts struct {
		in, out, cw, cr int64
		model, day      string
	}
	byID := map[string]counts{}
	models := map[string]bool{}
	var anon []counts
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		raw := sc.Bytes()
		if len(raw) == 0 || !strings.Contains(string(raw), `"usage"`) {
			continue
		}
		var l line
		if json.Unmarshal(raw, &l) != nil || l.Type != "assistant" || l.Message == nil || l.Message.Usage == nil {
			continue
		}
		u := l.Message.Usage
		c := counts{in: u.Input, out: u.Output, cw: u.CacheWrite, cr: u.CacheRead, model: l.Message.Model}
		if !l.Timestamp.IsZero() {
			c.day = l.Timestamp.Local().Format("2006-01-02")
		}
		if l.Message.Model != "" && l.Message.Model != "<synthetic>" {
			models[l.Message.Model] = true
		}
		if l.Message.ID == "" {
			anon = append(anon, c)
		} else {
			byID[l.Message.ID] = c
		}
	}
	if err := sc.Err(); err != nil {
		return domain.Usage{}, err
	}
	var u domain.Usage
	add := func(c counts) {
		u.Input += c.in
		u.Output += c.out
		u.CacheWrite += c.cw
		u.CacheRead += c.cr
		u.Messages++
		if c.model == "<synthetic>" {
			return // Claude Code's own placeholder messages cost nothing
		}
		cost, ok := Cost(c.model, c.in, c.out, c.cw, c.cr)
		if !ok {
			u.Unpriced++
		}
		u.CostUSD += cost
		sp := domain.Spend{Tokens: c.in + c.out + c.cw + c.cr, CostUSD: cost, Messages: 1}
		if c.day != "" {
			if u.Days == nil {
				u.Days = map[string]domain.Spend{}
			}
			u.Days[c.day] = u.Days[c.day].Plus(sp)
		}
		if c.model != "" {
			if u.ByModel == nil {
				u.ByModel = map[string]domain.Spend{}
			}
			u.ByModel[c.model] = u.ByModel[c.model].Plus(sp)
		}
	}
	for _, c := range byID {
		add(c)
	}
	for _, c := range anon {
		add(c)
	}
	for m := range models {
		u.Models = append(u.Models, m)
	}
	sort.Strings(u.Models)
	return u, nil
}

// ErrOutsideClaude means a transcript path is not inside ~/.claude.
var ErrOutsideClaude = errors.New("transcript is not under ~/.claude")

// ReadTranscript parses a transcript, but only a .jsonl file inside root
// (normally ~/.claude), so the hook API cannot be used to read other files.
func ReadTranscript(root, path string) (domain.Usage, error) {
	abs, err := Inside(root, path)
	if err != nil {
		return domain.Usage{}, err
	}
	f, err := os.Open(abs)
	if err != nil {
		return domain.Usage{}, err
	}
	defer f.Close()
	return Parse(f)
}

// Inside resolves path and checks it is a .jsonl file under root (normally
// ~/.claude), so the API can never be used to read other files.
func Inside(root, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(rootAbs); err == nil {
		rootAbs = resolved
	}
	rel, err := filepath.Rel(rootAbs, abs)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || filepath.Ext(abs) != ".jsonl" {
		return "", ErrOutsideClaude
	}
	return abs, nil
}

// ProjectDir is where Claude Code keeps the transcripts of sessions started
// in dir: ~/.claude/projects/<dir with every non-alphanumeric character as ->.
func ProjectDir(root, dir string) string {
	b := []byte(dir)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return filepath.Join(root, "projects", string(b))
}

// Latest returns the most recently written transcript in dir, or "".
func Latest(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestT := "", int64(0)
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".jsonl" {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().UnixNano() > bestT {
			best, bestT = filepath.Join(dir, e.Name()), fi.ModTime().UnixNano()
		}
	}
	return best
}
