package session

import "testing"

// What /model draws: a framed menu with a title, the options with their
// descriptions in a second column, and Claude Code's key hints under it.
func TestModelMenuIsDetected(t *testing.T) {
	screen := `
 ▐▛███▜▌   Claude Code
> /model
╭───────────────────────────────────────────────────────────────╮
│ Select model                                                  │
│ Switch between Claude models. Applies to this session.        │
│                                                               │
│ ❯ 1. Default (recommended)  Opus for complex work  ✔          │
│   2. Sonnet                 Everyday tasks                    │
│   3. Haiku                  Fastest for quick answers         │
╰───────────────────────────────────────────────────────────────╯
  Enter to confirm · Esc to exit
`
	m := OpenMenu(screen)
	if m == nil {
		t.Fatal("no menu found")
	}
	if m.Question != "Select model" || m.Cursor != 1 || len(m.Options) != 3 || m.Options[1] != "Sonnet                 Everyday tasks" {
		t.Fatalf("%+v", m)
	}
}
