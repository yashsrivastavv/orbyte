package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestLaunchCommandIncludesRolePrompt(t *testing.T) {
	a := Adapter{Command: []string{"claude"}, RolePrompt: true}
	argv := a.LaunchCommand(LaunchConfig{Name: "Sentry", Role: domain.RoleQA, Prompt: "test refunds"})
	if argv[0] != "claude" || argv[1] != "--append-system-prompt" || argv[len(argv)-1] != "test refunds" {
		t.Fatalf("argv %q", argv)
	}
	if !strings.Contains(argv[2], "Sentry, the QA agent") {
		t.Fatalf("role prompt %q", argv[2])
	}
	plain := Adapter{Command: []string{"sh", "-c", "cat"}}.LaunchCommand(LaunchConfig{Prompt: ""})
	if strings.Join(plain, " ") != "sh -c cat" {
		t.Fatalf("plain argv %q", plain)
	}
}

func TestInstallHooksKeepsUserHooks(t *testing.T) {
	wt := t.TempDir()
	path := filepath.Join(wt, SettingsFile)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	user := `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`
	if err := os.WriteFile(path, []byte(user), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // installing twice must not duplicate ORBYTE's entries
		if err := InstallHooks(wt, "/usr/local/bin/orbyte"); err != nil {
			t.Fatal(err)
		}
	}
	var got struct {
		Model string                      `json:"model"`
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Model != "opus" {
		t.Fatal("unrelated settings were lost")
	}
	if n := len(got.Hooks["Stop"]); n != 2 {
		t.Fatalf("Stop should have the user's hook + ours, got %d", n)
	}
	if got.Hooks["PreToolUse"][0]["matcher"] != "*" {
		t.Fatal("tool hooks need a matcher")
	}
	if !strings.Contains(string(raw), `'/usr/local/bin/orbyte' hooks claude-code stop`) {
		t.Fatalf("hook command missing:\n%s", raw)
	}
}

func TestActivityForEvent(t *testing.T) {
	cases := map[string]domain.Activity{
		"pre-tool-use": domain.ActivityActive, "stop": domain.ActivityIdle,
		"permission-request": domain.ActivityBlocked, "notification": domain.ActivityWaiting,
		"session-end": domain.ActivityExited,
	}
	for ev, want := range cases {
		if got, ok := ActivityForEvent(ev); !ok || got != want {
			t.Errorf("%s: got %v %v", ev, got, ok)
		}
	}
	if _, ok := ActivityForEvent("bogus"); ok {
		t.Fatal("unknown events must be ignored")
	}
}
