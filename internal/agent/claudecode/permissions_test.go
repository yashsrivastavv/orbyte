package claudecode

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestAllowedRulesTravelBetweenFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths in it are Unix ones")
	}
	a, b := t.TempDir(), t.TempDir()
	// What Claude Code writes on "Allow always" in agent a's folder.
	os.MkdirAll(filepath.Join(a, ".claude"), 0o755)
	os.WriteFile(filepath.Join(a, SettingsFile), []byte(`{"permissions":{"allow":["Bash(mvn test:*)","Read(`+a+`/target/**)","Bash(orbyte send:*)"]}}`), 0o644)
	got, err := AllowedRules(a)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"Bash(mvn test:*)", "Read(" + WorktreeToken + "/target/**)"}) {
		t.Fatalf("rules %q", got)
	}
	if err := InstallHooks(b, "/x/orbyte"); err != nil {
		t.Fatal(err)
	}
	if err := AddAllowed(b, append(OrbyteAllowed, got...)); err != nil {
		t.Fatal(err)
	}
	// Writing the hooks again keeps the list.
	if err := InstallHooks(b, "/x/orbyte"); err != nil {
		t.Fatal(err)
	}
	settings, _, _ := readSettings(b)
	list := allowList(settings)
	if !slices.Contains(list, "Bash(mvn test:*)") || !slices.Contains(list, "Read("+b+"/target/**)") || !slices.Contains(list, "Bash(orbyte ls:*)") {
		t.Fatalf("b's list %q", list)
	}
	if _, ok := settings["hooks"]; !ok {
		t.Fatal("hooks lost")
	}
	if err := RemoveAllowed(b, "Bash(mvn test:*)"); err != nil {
		t.Fatal(err)
	}
	settings, _, _ = readSettings(b)
	if slices.Contains(allowList(settings), "Bash(mvn test:*)") {
		t.Fatal("not removed")
	}
	// Nothing that starts, stops or deletes agents, pushes or posts.
	for _, r := range OrbyteAllowed {
		for _, risky := range []string{"spawn", "kill", "orbyte rm", "pr open", "pr comment:", "model", "restart", "archive", "core"} {
			if strings.Contains(r, risky) {
				t.Errorf("%s is pre-approved", r)
			}
		}
	}
}

// Windows hooks start the program directly; writing them again replaces them.
func TestWindowsHooks(t *testing.T) {
	h := hookFor("windows", `C:\Program Files\Orbyte\bin\orbyte.exe`, "stop")
	if h.Command != `C:\Program Files\Orbyte\bin\orbyte.exe` || !slices.Equal(h.Args, []string{"hooks", "claude-code", "stop"}) {
		t.Fatalf("%+v", h)
	}
	if !ownsEntry(map[string]any{"hooks": []any{map[string]any{"command": h.Command, "args": []any{"hooks", "claude-code", "stop"}}}}) {
		t.Error("not recognised as Orbyte's")
	}
}
