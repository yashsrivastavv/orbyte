package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

func TestLaunchCommandResumes(t *testing.T) {
	a := Adapter{Command: []string{"claude"}}
	argv := a.LaunchCommand(LaunchConfig{Role: domain.RoleCore, Resume: "5f1c2a90-aaaa-bbbb-cccc-0123456789ab", Prompt: "you were restarted"})
	if got := strings.Join(argv[len(argv)-3:], " "); got != "--resume 5f1c2a90-aaaa-bbbb-cccc-0123456789ab you were restarted" {
		t.Fatalf("argv %q", argv)
	}
	// Anything that is not a session id is never passed on.
	for _, bad := range []string{"--dangerously-skip-permissions", "../x", "a b"} {
		if strings.Contains(strings.Join(a.LaunchCommand(LaunchConfig{Resume: bad}), " "), "--resume") {
			t.Fatalf("resume %q passed", bad)
		}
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
	for i := 0; i < 2; i++ { // installing twice must not duplicate Orbyte's entries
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
	if runtime.GOOS != "windows" && !strings.Contains(string(raw), `'/usr/local/bin/orbyte' hooks claude-code stop`) {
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

func TestInterpretNotifications(t *testing.T) {
	cases := []struct {
		event string
		d     HookDetail
		want  domain.Activity
		need  bool
	}{
		{"notification", HookDetail{NotificationType: "idle_prompt", Message: "Claude is waiting for your input"}, domain.ActivityIdle, false},
		{"notification", HookDetail{NotificationType: "permission_prompt", Message: "Claude needs your permission to use Bash"}, domain.ActivityWaiting, true},
		{"notification", HookDetail{NotificationType: "elicitation_dialog", Message: "Pick one"}, domain.ActivityWaiting, true},
		{"notification", HookDetail{Message: "Claude is waiting for your input"}, domain.ActivityIdle, false},
		{"notification", HookDetail{Message: "Claude needs your permission to use Edit"}, domain.ActivityWaiting, true},
		{"permission-request", HookDetail{ToolName: "Bash", ToolSummary: "rm -rf build"}, domain.ActivityBlocked, true},
		{"stop", HookDetail{}, domain.ActivityIdle, false},
	}
	for _, c := range cases {
		a, reason, ok := Interpret(c.event, c.d)
		if !ok || a != c.want || (reason != "") != c.need {
			t.Errorf("%s %+v: got %q %q %v", c.event, c.d, a, reason, ok)
		}
	}
	if _, r, _ := Interpret("permission-request", HookDetail{ToolName: "Bash", ToolSummary: "rm -rf build"}); r != "Wants to use Bash: rm -rf build" {
		t.Errorf("reason = %q", r)
	}
	if _, _, ok := Interpret("notification", HookDetail{NotificationType: "something_new"}); ok {
		t.Error("unknown notification kinds should change nothing")
	}
}

func TestSummarizeToolInput(t *testing.T) {
	if got := SummarizeToolInput(map[string]any{"command": "go  test\n ./..."}); got != "go test ./..." {
		t.Errorf("got %q", got)
	}
	if got := SummarizeToolInput(map[string]any{"file_path": "/a/b.go", "content": "x"}); got != "/a/b.go" {
		t.Errorf("got %q", got)
	}
}

func TestLaunchModelAndContinue(t *testing.T) {
	a := Adapter{Command: []string{"claude"}}
	got := strings.Join(a.LaunchCommand(LaunchConfig{Prompt: "fix it", Model: "sonnet"}), " ")
	if got != "claude --model sonnet fix it" {
		t.Fatalf("got %q", got)
	}
	got = strings.Join(a.LaunchCommand(LaunchConfig{Prompt: "fix it", Model: "opus", Continue: true}), " ")
	if got != "claude --model opus --continue" {
		t.Fatalf("continue must not resend the task: %q", got)
	}
	for _, bad := range []string{"--dangerously-skip-permissions", "a b", "x;rm"} {
		if ValidModel(bad) == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
	if ValidModel("claude-sonnet-5-5") != nil || ValidModel("sonnet[1m]") != nil {
		t.Error("ids and aliases should pass")
	}
}

func TestStatusLineSettings(t *testing.T) {
	a := Adapter{Command: []string{"claude"}, RolePrompt: true, StatusLine: "'/opt/Orbyte/orbyte' statusline"}
	argv := a.LaunchCommand(LaunchConfig{Name: "Forge", Role: "dev", Prompt: "go"})
	i := slices.Index(argv, "--settings")
	if i < 0 || !strings.Contains(argv[i+1], `"command":"'/opt/Orbyte/orbyte' statusline"`) || !strings.Contains(argv[i+1], `"type":"command"`) {
		t.Fatalf("argv: %q", argv)
	}
	// Your own --settings in ORBYTE_CLAUDE_ARGS wins: Orbyte adds none.
	a.ExtraArgs = []string{"--settings", "/x.json"}
	n := 0
	for _, x := range a.LaunchCommand(LaunchConfig{Name: "Forge", Role: "dev"}) {
		if x == "--settings" {
			n++
		}
	}
	if argv := a.LaunchCommand(LaunchConfig{Name: "Forge", Role: "dev"}); n != 1 {
		t.Fatalf("two --settings: %q", argv)
	}
	// The stand-in agent (ORBYTE_AGENT_CMD) gets none.
	if argv := (Adapter{Command: []string{"fake"}, StatusLine: "x"}).LaunchCommand(LaunchConfig{Name: "F"}); slices.Contains(argv, "--settings") {
		t.Fatalf("stand-in: %q", argv)
	}
}
