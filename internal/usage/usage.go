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

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

type line struct {
	Type    string `json:"type"`
	Message *struct {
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
	type counts struct{ in, out, cw, cr int64 }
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
		c := counts{u.Input, u.Output, u.CacheWrite, u.CacheRead}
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
	abs, err := filepath.Abs(path)
	if err != nil {
		return domain.Usage{}, err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return domain.Usage{}, err
	}
	if resolved, err := filepath.EvalSymlinks(rootAbs); err == nil {
		rootAbs = resolved
	}
	rel, err := filepath.Rel(rootAbs, abs)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || filepath.Ext(abs) != ".jsonl" {
		return domain.Usage{}, ErrOutsideClaude
	}
	f, err := os.Open(abs)
	if err != nil {
		return domain.Usage{}, err
	}
	defer f.Close()
	return Parse(f)
}
