package session

import (
	"strings"
	"testing"
)

func TestDetectMenu(t *testing.T) {
	cases := []struct {
		name, screen, question string
		options                []string
	}{
		{"trust, classic", `
╭──────────────────────────────────────────────────────────────────────────────╮
│                                                                              │
│ Do you trust the files in this folder?                                       │
│                                                                              │
│ /Users/yashsrivastava/.orbyte/worktrees/inaura-web/m-b48bca                  │
│                                                                              │
│ Claude Code may read, write, or execute files contained in this directory.  │
│ This can pose security risks, so only use files from trusted sources.        │
│                                                                              │
│ ❯ 1. Yes, proceed                                                            │
│   2. No, exit                                                                │
│                                                                              │
╰──────────────────────────────────────────────────────────────────────────────╯
   Enter to confirm · Esc to exit
`, "Do you trust the files in this folder?", []string{"Yes, proceed", "No, exit"}},

		{"trust, newer wording", `
 Accessing workspace:

 /Users/yashsrivastava/.orbyte/worktrees/inaura-web/m-b48bca

 Quick safety check: Is this a project you created or one you trust? (Like your own code, a well-known
 open source project, or work from your team). If not, take a moment to review what's in this folder first.

 Claude Code'll be able to read, edit, and execute files here.

 Security guide

 ❯ 1. Yes, I trust this folder
   2. No, exit

 Enter to confirm · Esc to cancel
`, "Quick safety check: Is this a project you created or one you trust?", []string{"Yes, I trust this folder", "No, exit"}},

		{"new MCP server", `
 New MCP server found in .mcp.json: linear

 MCP servers may execute code or access system resources. All tool calls require approval.

 ❯ 1. Use this and all future MCP servers in this project
   2. Use this MCP server
   3. Continue without using this MCP server

 Enter to confirm · Esc to reject all
`, "New MCP server found in .mcp.json: linear",
			[]string{"Use this and all future MCP servers in this project", "Use this MCP server", "Continue without using this MCP server"}},
	}
	for _, c := range cases {
		got := DetectMenu(c.screen)
		if got == nil {
			t.Fatalf("%s: no menu found", c.name)
		}
		if got.Question != c.question || strings.Join(got.Options, "|") != strings.Join(c.options, "|") {
			t.Fatalf("%s: got %q %q", c.name, got.Question, got.Options)
		}
	}

	for name, screen := range map[string]string{
		"welcome screen": `
╭───────────────────────────────────────────╮
│ ✻ Welcome to Claude Code!                 │
│   cwd: /Users/y/.orbyte/worktrees/x       │
╰───────────────────────────────────────────╯
> Try "fix lint errors"
`,
		"numbered steps in a reply": `
⏺ Here's the plan:
  1. Add the migration
  2. Update the handler
  3. Write tests
>
`,
		"options out of order": `
Pick one?
 1. a
 3. c
Enter to confirm
`,
		"blank": "",
	} {
		if got := DetectMenu(screen); got != nil {
			t.Fatalf("%s: found a menu %+v", name, got)
		}
	}
}
