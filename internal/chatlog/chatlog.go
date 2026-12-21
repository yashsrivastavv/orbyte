// Package chatlog turns a Claude Code transcript (the JSONL file Claude Code
// writes under ~/.claude/projects) into a conversation a person can read:
// messages, Claude's replies, and each tool call with its result. It is the
// Chat view of an agent whose Terminal view is the live tmux screen; both show
// the same running Claude Code session.
package chatlog

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Item is one entry of the conversation.
type Item struct {
	// Kind is "user" (a message typed or sent to the agent), "assistant"
	// (Claude's text), "tool" (a tool call and its result) or "note" (a slash
	// command, its output, an interruption, a compaction).
	Kind   string    `json:"kind"`
	Text   string    `json:"text,omitempty"`
	Tool   string    `json:"tool,omitempty"`
	Input  string    `json:"input,omitempty"`  // the call in one line
	Result string    `json:"result,omitempty"` // the start of the tool's output
	Error  bool      `json:"error,omitempty"`
	Done   bool      `json:"done,omitempty"` // the tool has answered
	At     time.Time `json:"at,omitempty"`
	// From is who sent a user message ("You", "Orbyte", an agent's name);
	// filled in by the daemon, which knows who sent what.
	From string `json:"from,omitempty"`
	// Task marks the agent's first message: the task it was started with.
	Task bool `json:"task,omitempty"`
	// Images is how many pictures came with a message.
	Images int `json:"images,omitempty"`
	// Updates is what Orbyte told Core about the crew along with this
	// message; the chat shows it as one collapsed line. Filled in by the daemon.
	Updates []string `json:"updates,omitempty"`

	toolID, msgID string
}

const (
	maxText   = 20000
	maxResult = 4000
	maxItems  = 2000
)

// Log reads one transcript incrementally: each Update parses only what was
// appended since the last one.
type Log struct {
	mu      sync.Mutex
	path    string
	off     int64
	partial []byte
	items   []Item
	tools   map[string]int
	rev     int64
	// ver[i] is the revision at which items[i] last changed, so a reader
	// can ask for only what changed since its last look.
	ver  []int64
	next int64 // the revision this Update will end at
	// base is the number of items[0] in the whole conversation (older ones
	// are dropped past maxItems); gen changes when the conversation starts
	// over (a new file after /clear), so readers start over too.
	base int64
	gen  int64
}

// Update reads what path gained since the last call. A different path (after
// /clear Claude Code starts a new file) or a shorter file starts over.
func (l *Log) Update(path string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if path != l.path || fi.Size() < l.off {
		l.path, l.off, l.partial, l.items, l.tools, l.ver, l.base = path, 0, nil, nil, map[string]int{}, nil, 0
		l.rev++
		l.gen++
	}
	if fi.Size() == l.off {
		return nil
	}
	l.next = l.rev + 1
	if _, err := f.Seek(l.off, io.SeekStart); err != nil {
		return err
	}
	buf, err := io.ReadAll(io.LimitReader(f, fi.Size()-l.off))
	if err != nil {
		return err
	}
	l.off += int64(len(buf))
	data := append(l.partial, buf...)
	last := bytes.LastIndexByte(data, '\n')
	if last < 0 {
		l.partial = data
		return nil
	}
	l.partial = append([]byte(nil), data[last+1:]...)
	for _, line := range bytes.Split(data[:last], []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) > 0 {
			l.line(line)
		}
	}
	if len(l.items) > maxItems {
		drop := len(l.items) - maxItems
		l.items = append([]Item(nil), l.items[drop:]...)
		l.ver = append([]int64(nil), l.ver[drop:]...)
		l.base += int64(drop)
		for id, i := range l.tools {
			if i < drop {
				delete(l.tools, id)
			} else {
				l.tools[id] = i - drop
			}
		}
	}
	l.rev++
	return nil
}

// Snapshot returns a copy of the last max items and a revision that changes
// whenever they do.
func (l *Log) Snapshot(max int) ([]Item, int64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	items := l.items
	more := false
	if max > 0 && len(items) > max {
		items, more = items[len(items)-max:], true
	}
	return append([]Item(nil), items...), l.rev, more
}

// Len is how many items the conversation has in all.
func (l *Log) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}

// Rev is the current revision.
func (l *Log) Rev() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rev
}

type entry struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	IsSidechain      bool            `json:"isSidechain"`
	IsMeta           bool            `json:"isMeta"`
	IsCompactSummary bool            `json:"isCompactSummary"`
	Timestamp        time.Time       `json:"timestamp"`
	Content          json.RawMessage `json:"content"`
	// Attachment is what Claude Code adds to a turn, such as a message you
	// sent while it was working ("queued_command").
	Attachment *struct {
		Type   string          `json:"type"`
		Prompt json.RawMessage `json:"prompt"`
	} `json:"attachment"`
	// Payload is a Codex rollout line's body.
	Payload *codexPayload `json:"payload"`
	Message *struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     map[string]any  `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (l *Log) line(raw []byte) {
	var e entry
	if json.Unmarshal(raw, &e) != nil || e.IsSidechain {
		return
	}
	switch e.Type {
	case "response_item":
		l.codexLine(e)
	case "attachment":
		// A message sent while Claude was working: it reads it mid-turn, so it
		// belongs here in the conversation, between the steps around it.
		if a := e.Attachment; a != nil && a.Type == "queued_command" {
			var s string
			if json.Unmarshal(a.Prompt, &s) != nil {
				var blocks []block
				_ = json.Unmarshal(a.Prompt, &blocks)
				var parts []string
				for _, b := range blocks {
					if b.Type == "text" {
						parts = append(parts, b.Text)
					}
				}
				s = strings.Join(parts, "\n")
			}
			if strings.TrimSpace(s) != "" {
				l.userText(s, e.Timestamp)
			}
		}
	case "system":
		if e.Subtype == "compact_boundary" {
			l.add(Item{Kind: "note", Text: "Conversation compacted", At: e.Timestamp})
		}
	case "user":
		if e.IsMeta || e.Message == nil {
			return
		}
		if e.IsCompactSummary {
			l.add(Item{Kind: "note", Text: "Earlier conversation summarized for Claude", At: e.Timestamp})
			return
		}
		var s string
		if json.Unmarshal(e.Message.Content, &s) == nil {
			l.userText(s, e.Timestamp)
			return
		}
		var blocks []block
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			return
		}
		before, images := len(l.items), 0
		for _, b := range blocks {
			switch b.Type {
			case "text":
				l.userText(b.Text, e.Timestamp)
			case "image":
				images++
			case "tool_result":
				if i, ok := l.tools[b.ToolUseID]; ok {
					l.items[i].Result = clip(resultText(b.Content), maxResult)
					l.items[i].Error = b.IsError
					l.items[i].Done = true
					l.touch(i)
				}
			}
		}
		if images > 0 {
			// Pictures go with the words sent alongside them.
			if n := len(l.items); n > before && l.items[n-1].Kind == "user" {
				l.items[n-1].Images += images
			} else {
				l.add(Item{Kind: "user", At: e.Timestamp, Images: images})
			}
		}
	case "assistant":
		if e.Message == nil {
			return
		}
		var blocks []block
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				t := strings.TrimSpace(b.Text)
				if t == "" || t == "(no content)" {
					continue
				}
				// One reply can arrive as several lines (one per block).
				if n := len(l.items); n > 0 && l.items[n-1].Kind == "assistant" && l.items[n-1].msgID == e.Message.ID && e.Message.ID != "" {
					l.items[n-1].Text = clip(l.items[n-1].Text+"\n\n"+t, maxText)
					l.touch(n - 1)
					continue
				}
				l.add(Item{Kind: "assistant", Text: clip(t, maxText), At: e.Timestamp, msgID: e.Message.ID})
			case "tool_use":
				l.add(Item{Kind: "tool", Tool: b.Name, Input: summarize(b.Name, b.Input), At: e.Timestamp, toolID: b.ID})
				l.tools[b.ID] = len(l.items) - 1
			}
		}
	}
}

func (l *Log) add(it Item) {
	l.items = append(l.items, it)
	l.ver = append(l.ver, l.next)
}

// touch marks item i as changed in this Update.
func (l *Log) touch(i int) {
	if i >= 0 && i < len(l.ver) {
		l.ver[i] = l.next
	}
}

// Numbered is an item with its number in the whole conversation.
type Numbered struct {
	Item
	N int64 `json:"n"`
	// Out says the tool has output, which is left out of pages and deltas
	// (fetched with Get when you open the step).
	Out bool `json:"out,omitempty"`
}

// View is a page or a delta of the conversation.
type View struct {
	Items []Numbered
	// Start is the number of the first item of the page (for a delta, the
	// page's own start is unchanged); Base is the oldest item still kept.
	Start, Base int64
	Rev, Gen    int64
}

func (l *Log) numbered(i int, light bool) Numbered {
	it := l.items[i]
	n := Numbered{Item: it, N: l.base + int64(i)}
	if light && it.Kind == "tool" {
		n.Out = it.Result != ""
		n.Result = ""
	}
	return n
}

// Page returns up to limit items before item number before (before < 0:
// the newest), tool output left out.
func (l *Log) Page(before int64, limit int) View {
	l.mu.Lock()
	defer l.mu.Unlock()
	end := len(l.items)
	if before >= 0 {
		end = int(min(max(before-l.base, 0), int64(len(l.items))))
	}
	start := max(end-limit, 0)
	v := View{Start: l.base + int64(start), Base: l.base, Rev: l.rev, Gen: l.gen}
	for i := start; i < end; i++ {
		v.Items = append(v.Items, l.numbered(i, true))
	}
	return v
}

// Since returns the items that changed after revision rev (new ones and
// tools whose result came in), tool output left out.
func (l *Log) Since(rev int64) View {
	l.mu.Lock()
	defer l.mu.Unlock()
	v := View{Base: l.base, Rev: l.rev, Gen: l.gen}
	for i := len(l.items) - 1; i >= 0; i-- {
		if l.ver[i] <= rev {
			continue
		}
		v.Items = append(v.Items, l.numbered(i, true))
	}
	// Oldest first.
	for a, b := 0, len(v.Items)-1; a < b; a, b = a+1, b-1 {
		v.Items[a], v.Items[b] = v.Items[b], v.Items[a]
	}
	return v
}

// Get returns item number n in full (a tool's output included).
func (l *Log) Get(n int64) (Item, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := n - l.base
	if i < 0 || i >= int64(len(l.items)) {
		return Item{}, false
	}
	return l.items[i], true
}

// Gen changes when the conversation starts over.
func (l *Log) Gen() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gen
}

// codexPayload is the body of a Codex rollout line (~/.codex/sessions/...):
// a message, a tool call or a tool's output.
type codexPayload struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Input     string          `json:"input"`
	CallID    string          `json:"call_id"`
	Output    json.RawMessage `json:"output"`
	ID        string          `json:"id"`
}

// codexLine reads one Codex response item: what you and Orbyte sent, Codex's
// replies, and its tool calls with their output. Codex's own instructions
// (role developer) and its environment notes are left out.
func (l *Log) codexLine(e entry) {
	p := e.Payload
	if p == nil {
		return
	}
	switch p.Type {
	case "message":
		var parts []string
		for _, c := range p.Content {
			if c.Type == "input_text" || c.Type == "output_text" || c.Type == "text" {
				parts = append(parts, c.Text)
			}
		}
		t := strings.TrimSpace(strings.Join(parts, "\n\n"))
		switch {
		case t == "":
		case p.Role == "user":
			if strings.HasPrefix(t, "<environment_context>") || strings.HasPrefix(t, "<user_instructions>") || strings.HasPrefix(t, "# AGENTS.md") {
				return
			}
			l.userText(t, e.Timestamp)
		case p.Role == "assistant":
			l.add(Item{Kind: "assistant", Text: clip(t, maxText), At: e.Timestamp, msgID: p.ID})
		}
	case "function_call", "custom_tool_call", "local_shell_call":
		in := map[string]any{}
		if p.Arguments != "" {
			_ = json.Unmarshal([]byte(p.Arguments), &in)
		}
		summary := summarize(p.Name, in)
		if cmd, ok := in["cmd"].(string); ok && summary == "" {
			summary = clip(strings.Join(strings.Fields(cmd), " "), 240)
		}
		if cmd, ok := in["command"].([]any); ok {
			var words []string
			for _, w := range cmd {
				if s, ok := w.(string); ok {
					words = append(words, s)
				}
			}
			// shell calls arrive as ["bash", "-lc", "<script>"]
			if n := len(words); n >= 3 && (words[n-2] == "-lc" || words[n-2] == "-c") {
				words = words[n-1:]
			}
			summary = clip(strings.Join(strings.Fields(strings.Join(words, " ")), " "), 240)
		}
		if summary == "" && p.Input != "" {
			summary = codexPatchFiles(p.Input)
		}
		name := p.Name
		if name == "" {
			name = "shell"
		}
		l.add(Item{Kind: "tool", Tool: name, Input: summary, At: e.Timestamp, toolID: p.CallID})
		if p.CallID != "" {
			l.tools[p.CallID] = len(l.items) - 1
		}
	case "function_call_output", "custom_tool_call_output":
		i, ok := l.tools[p.CallID]
		if !ok {
			return
		}
		out := ""
		var s string
		if json.Unmarshal(p.Output, &s) == nil {
			out = s
		} else {
			var o struct {
				Output   string `json:"output"`
				Metadata struct {
					ExitCode *int `json:"exit_code"`
				} `json:"metadata"`
			}
			if json.Unmarshal(p.Output, &o) == nil {
				out = o.Output
				l.items[i].Error = o.Metadata.ExitCode != nil && *o.Metadata.ExitCode != 0
				l.touch(i)
			}
		}
		// Output given as a JSON string may itself be {"output": ..., "metadata": ...}.
		var o struct {
			Output   string `json:"output"`
			Metadata struct {
				ExitCode *int `json:"exit_code"`
			} `json:"metadata"`
		}
		if strings.HasPrefix(strings.TrimSpace(out), "{") && json.Unmarshal([]byte(out), &o) == nil && o.Output != "" {
			out = o.Output
			l.items[i].Error = o.Metadata.ExitCode != nil && *o.Metadata.ExitCode != 0
		}
		l.items[i].Result = clip(strings.TrimSpace(ansiRE.ReplaceAllString(out, "")), maxResult)
		l.items[i].Done = true
		l.touch(i)
	}
}

// codexPatchFiles names the files an apply_patch call touches.
func codexPatchFiles(patch string) string {
	var files []string
	for _, ln := range strings.Split(patch, "\n") {
		for _, pre := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: "} {
			if strings.HasPrefix(ln, pre) {
				files = append(files, strings.TrimSpace(strings.TrimPrefix(ln, pre)))
			}
		}
	}
	return clip(strings.Join(files, ", "), 240)
}

var (
	ansiRE     = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	reminderRE = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	tagRE      = func(tag string) *regexp.Regexp {
		return regexp.MustCompile(`(?s)<` + tag + `>(.*?)</` + tag + `>`)
	}
	cmdNameRE   = tagRE("command-name")
	cmdArgsRE   = tagRE("command-args")
	stdoutRE    = tagRE("local-command-stdout")
	stderrRE    = tagRE("local-command-stderr")
	bashInRE    = tagRE("bash-input")
	bashOutRE   = tagRE("bash-stdout")
	bashErrRE   = tagRE("bash-stderr")
	interruptRE = regexp.MustCompile(`^\[Request interrupted by user`)
	// How Claude Code words a message you sent while it worked, in versions
	// that write it into the conversation as text.
	queuedRE = regexp.MustCompile(`(?s)^(?:<system-reminder>\s*)?The user sent the following message:\s*\n(.*?)\n\s*(?:Please address this message and continue with your tasks\.)?\s*(?:</system-reminder>)?\s*$`)
)

func inner(re *regexp.Regexp, s string) (string, bool) {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(ansiRE.ReplaceAllString(m[1], "")), true
}

// pastedRE is how Claude Code keeps a long pasted message (Orbyte types
// messages by pasting): the words inside are what was sent.
var pastedRE = regexp.MustCompile(`(?s)<pasted_content[^>]*>\s*(.*?)\s*</pasted_content[^>]*>`)

func (l *Log) userText(s string, at time.Time) {
	s = pastedRE.ReplaceAllString(s, "$1")
	if m := queuedRE.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		s = m[1] // a message you sent mid-turn, wrapped as a reminder
	}
	s = strings.TrimSpace(reminderRE.ReplaceAllString(s, ""))
	if s == "" {
		return
	}
	if name, ok := inner(cmdNameRE, s); ok {
		args, _ := inner(cmdArgsRE, s)
		l.add(Item{Kind: "note", Text: strings.TrimSpace(name + " " + args), At: at})
		return
	}
	if out, ok := inner(stdoutRE, s); ok {
		if out != "" {
			l.add(Item{Kind: "note", Text: clip(out, maxResult), At: at})
		}
		return
	}
	if out, ok := inner(stderrRE, s); ok {
		if out != "" {
			l.add(Item{Kind: "note", Text: clip(out, maxResult), Error: true, At: at})
		}
		return
	}
	if cmd, ok := inner(bashInRE, s); ok {
		l.add(Item{Kind: "tool", Tool: "Shell", Input: cmd, At: at})
		return
	}
	if out, ok := inner(bashOutRE, s); ok {
		errOut, _ := inner(bashErrRE, s)
		if n := len(l.items); n > 0 && l.items[n-1].Tool == "Shell" && !l.items[n-1].Done {
			l.items[n-1].Result = clip(strings.TrimSpace(out+"\n"+errOut), maxResult)
			l.items[n-1].Error = errOut != ""
			l.items[n-1].Done = true
		}
		return
	}
	if interruptRE.MatchString(s) {
		l.add(Item{Kind: "note", Text: "Interrupted", At: at})
		return
	}
	// The task is the conversation's first message. A conversation that
	// goes on from an earlier one (Core started again) opens with other
	// things, and its first message here is yours, not a task.
	first := true
	for _, it := range l.items {
		if it.Kind != "note" {
			first = false
			break
		}
	}
	l.add(Item{Kind: "user", Text: clip(s, maxText), At: at, Task: first})
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(ansiRE.ReplaceAllString(s, ""))
	}
	var parts []block
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out []string
	for _, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, p.Text)
		case "image":
			out = append(out, "[image]")
		}
	}
	return strings.TrimSpace(ansiRE.ReplaceAllString(strings.Join(out, "\n"), ""))
}

// summarize shows a tool call in one line: the file, command, pattern or
// description it was given.
func summarize(tool string, in map[string]any) string {
	str := func(k string) string {
		v, _ := in[k].(string)
		return strings.Join(strings.Fields(v), " ")
	}
	switch tool {
	case "TodoWrite":
		if todos, ok := in["todos"].([]any); ok {
			return plural(len(todos), "item")
		}
	case "Task", "Agent":
		if d := str("description"); d != "" {
			return d
		}
	}
	for _, k := range []string{"command", "file_path", "notebook_path", "url", "pattern", "path", "query", "description", "skill", "prompt"} {
		if v := str(k); v != "" {
			return clip(v, 240)
		}
	}
	return ""
}

func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	return strconv.Itoa(n) + " " + w + "s"
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && cut < len(s) && s[cut]&0xC0 == 0x80 { // not mid-rune
		cut--
	}
	return s[:cut] + "\n…"
}
