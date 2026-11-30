package jira

import (
	"encoding/json"
	"strconv"
	"strings"
)

// adfNode is the subset of Atlassian Document Format that Orbyte reads.
type adfNode struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Content []adfNode       `json:"content"`
	Attrs   json.RawMessage `json:"attrs"`
	Marks   []struct {
		Type  string `json:"type"`
		Attrs struct {
			Href string `json:"href"`
		} `json:"attrs"`
	} `json:"marks"`
}

// ADFToText flattens an Atlassian Document Format value into plain text with
// paragraphs, list bullets and code blocks kept readable for an agent prompt.
// A plain JSON string (older APIs) is returned as is.
func ADFToText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var doc adfNode
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	var b strings.Builder
	walk(&b, doc, "")
	return strings.TrimSpace(collapseBlankLines(b.String()))
}

func walk(b *strings.Builder, n adfNode, indent string) {
	switch n.Type {
	case "text":
		b.WriteString(n.Text)
		// A linked word keeps its target: agents (and the repository check)
		// need the URL, not just the words it was hidden behind.
		for _, m := range n.Marks {
			if m.Type == "link" && m.Attrs.Href != "" && strings.TrimSpace(n.Text) != m.Attrs.Href {
				b.WriteString(" (" + m.Attrs.Href + ")")
			}
		}
	case "hardBreak":
		b.WriteString("\n" + indent)
	case "blockCard", "embedCard":
		var a struct{ URL string }
		_ = json.Unmarshal(n.Attrs, &a)
		if a.URL != "" {
			b.WriteString(a.URL + "\n\n" + indent)
		}
	case "mention", "emoji", "inlineCard", "status", "date":
		var a struct{ Text, ShortName, URL string }
		_ = json.Unmarshal(n.Attrs, &a)
		switch {
		case a.Text != "":
			b.WriteString(a.Text)
		case a.ShortName != "":
			b.WriteString(a.ShortName)
		case a.URL != "":
			b.WriteString(a.URL)
		}
	case "paragraph", "heading":
		for _, c := range n.Content {
			walk(b, c, indent)
		}
		b.WriteString("\n\n" + indent)
	case "bulletList", "orderedList":
		for i, item := range n.Content {
			marker := "- "
			if n.Type == "orderedList" {
				marker = strconv.Itoa(i+1) + ". "
			}
			b.WriteString(marker)
			for _, c := range item.Content {
				walk(b, c, indent+"  ")
			}
			trimTrailing(b)
			b.WriteString("\n" + indent)
		}
		b.WriteString("\n" + indent)
	case "codeBlock":
		b.WriteString("```\n")
		for _, c := range n.Content {
			walk(b, c, indent)
		}
		b.WriteString("\n```\n\n" + indent)
	default:
		for _, c := range n.Content {
			walk(b, c, indent)
		}
	}
}

func trimTrailing(b *strings.Builder) {
	s := strings.TrimRight(b.String(), " \n")
	b.Reset()
	b.WriteString(s)
}

func collapseBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, l := range lines {
		l = strings.TrimRight(l, " ")
		if l == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// TextToADF wraps plain text as an ADF document, one paragraph per line block.
func TextToADF(text string) map[string]any {
	var paras []any
	for _, block := range strings.Split(strings.TrimSpace(text), "\n\n") {
		var content []any
		for i, line := range strings.Split(block, "\n") {
			if i > 0 {
				content = append(content, map[string]any{"type": "hardBreak"})
			}
			if line != "" {
				content = append(content, map[string]any{"type": "text", "text": line})
			}
		}
		paras = append(paras, map[string]any{"type": "paragraph", "content": content})
	}
	return map[string]any{"type": "doc", "version": 1, "content": paras}
}
