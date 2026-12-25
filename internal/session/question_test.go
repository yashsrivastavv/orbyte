package session

import (
	"slices"
	"strings"
	"testing"
)

const rule = "────────────────────────────────────────────────"

func TestQuestionWithDescriptions(t *testing.T) {
	a := OpenMenu("● Earlier text\n" + rule + `
 ☐ Storage

 Which database should the service use?

 ❯ 1. Postgres
      Runs in the cluster already
   2. SQLite
      One file, no server
   3. Type something.
` + rule + `
   4. Chat about this

 Enter to select · Tab/Arrow keys to navigate · Esc to cancel`)
	if a == nil || a.Question != "Which database should the service use?" || a.Multi || a.Write != 3 || a.Body != "" {
		t.Fatalf("%+v", a)
	}
	if !slices.Equal(a.Options, []string{"Postgres", "SQLite", "Type something.", "Chat about this"}) || a.Notes[0] != "Runs in the cluster already" || a.Notes[1] != "One file, no server" || a.Notes[3] != "" {
		t.Fatalf("%q %q", a.Options, a.Notes)
	}
}

func TestPermissionShowsWhatItRuns(t *testing.T) {
	a := OpenMenu("● Working\n" + rule + `
 Bash command

   docker compose up -d \
     --build api
   Start the API

 Do you want to proceed?
 ❯ 1. Yes
   2. Yes, and don't ask again for docker compose commands
   3. No, and tell Claude what to do differently (esc)

 Esc to cancel · Tab to amend`)
	if a == nil || !IsYesNo(a) || !strings.HasPrefix(a.Body, "Bash command\n\n  docker compose up -d \\\n    --build api") || strings.Contains(a.Body, "Working") {
		t.Fatalf("%+v", a)
	}
}

func TestTickBoxes(t *testing.T) {
	a := OpenMenu(rule + `
 ☐ Checks   ✔ Submit

 Which checks should run?

   1. [✔] Unit
 ❯ 2. [ ] Lint
      Style only
   3. [ ] Type something
      Submit

 Enter to select · Tab/Arrow keys to navigate · Esc to cancel`)
	if a == nil || !a.Multi || !slices.Equal(a.Checked, []bool{true, false, false}) || a.Options[1] != "Lint" || a.Notes[1] != "Style only" || a.Notes[2] != "" || a.Cursor != 2 || a.Write != 3 {
		t.Fatalf("%+v", a)
	}
	b := OpenMenu(` 2 new MCP servers found in .mcp.json
 Select any you wish to enable.

   [✔] code-review-graph
 ❯ [ ] linear

 Space to select · Enter to confirm · Esc to reject all`)
	if b == nil || !b.Multi || b.Cursor != 2 || !slices.Equal(b.Options, []string{"code-review-graph", "linear"}) || !slices.Equal(b.Checked, []bool{true, false}) || !strings.HasPrefix(b.Question, "2 new MCP servers found") {
		t.Fatalf("%+v", b)
	}
	if c := OpenMenu("● My todo list:\n  [ ] write tests\n  [✔] build\n\n> \n  ? for shortcuts"); c != nil {
		t.Fatalf("a list in a reply is not a question: %+v", c)
	}
}
