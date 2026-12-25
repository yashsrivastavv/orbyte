package domain

import (
	"regexp"
	"strings"
)

// Paragraphs Orbyte puts before a task for the agent, not part of its title.
var orbytePreamble = regexp.MustCompile(`^(This continues an existing (pull|merge) request: |Note from Orbyte: )`)

// What Orbyte puts before a title on its line: the ticket or the mission,
// which are shown beside it.
var titlePrefix = regexp.MustCompile(`^(Jira ticket [A-Z][A-Z0-9]+-\d+: *|Mission [^,\n]+, task [^:\n]+: *)`)

// MaxTitle bounds a title, in characters.
const MaxTitle = 110

// TaskTitle is a short title for a task: its first line, without what Orbyte
// wrote around it, cut at a word.
func TaskTitle(prompt string) string {
	text := strings.TrimSpace(prompt)
	for orbytePreamble.MatchString(text) {
		_, rest, ok := strings.Cut(text, "\n\n")
		if rest = strings.TrimSpace(rest); !ok || rest == "" {
			break
		}
		text = rest
	}
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(strings.TrimLeft(line, "# "))
	if t := titlePrefix.ReplaceAllString(line, ""); t != "" {
		line = t
	}
	r := []rune(line)
	if len(r) <= MaxTitle {
		return line
	}
	cut := string(r[:MaxTitle])
	if i := strings.LastIndexByte(cut, ' '); i > MaxTitle/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:(") + "…"
}
