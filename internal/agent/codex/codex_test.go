package codex

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestLaunchCommand(t *testing.T) {
	a := Adapter{Command: []string{"codex"}, OrbyteBin: "/opt/it's/orbyte"}
	argv := a.LaunchCommand(LaunchConfig{Name: "Ada", Role: domain.RoleDev, Prompt: "fix \"the\" bug", Model: "gpt-6.2", TrustHooks: true})
	got := strings.Join(argv, "\x00")
	for _, want := range []string{
		"developer_instructions=\"You are Ada, the Dev agent",
		`hooks.Stop=[{hooks=[{type="command",command="'/opt/it'\"'\"'s/orbyte' hooks codex stop",timeout=10}]}]`,
		"--dangerously-bypass-hook-trust", "--model\x00gpt-6.2",
	} {
		if !strings.Contains(got, want) && !(runtime.GOOS == "windows" && strings.HasPrefix(want, "hooks.")) {
			t.Errorf("argv lacks %q:\n%q", want, argv)
		}
	}
	if argv[len(argv)-1] != `fix "the" bug` {
		t.Errorf("prompt last: %q", argv[len(argv)-1])
	}
	cont := a.LaunchCommand(LaunchConfig{Name: "Ada", Role: domain.RoleDev, Continue: true, Prompt: "x"})
	if cont[1] != "resume" || cont[2] != "--last" || cont[len(cont)-1] == "x" {
		t.Errorf("continue: %q", cont)
	}
	if strings.Contains(strings.Join(cont, " "), "bypass-hook-trust") {
		t.Error("bypass without TrustHooks")
	}
	if bad := a.LaunchCommand(LaunchConfig{Model: "--yolo"}); strings.Contains(strings.Join(bad, " "), "--yolo") {
		t.Error("flag-shaped model passed through")
	}
}

func TestTOMLString(t *testing.T) {
	if got := tomlString("a\"b\\c\nd\x01"); got != `"a\"b\\c\nd\u0001"` {
		t.Fatal(got)
	}
}

func TestRepoHasHooks(t *testing.T) {
	dir := t.TempDir()
	if RepoHasHooks(dir) {
		t.Fatal("empty repo")
	}
	os.MkdirAll(filepath.Join(dir, ".codex"), 0o755)
	os.WriteFile(filepath.Join(dir, ".codex", "config.toml"), []byte("model = \"x\"\n"), 0o644)
	if RepoHasHooks(dir) {
		t.Fatal("config without hooks")
	}
	os.WriteFile(filepath.Join(dir, ".codex", "config.toml"), []byte("[[hooks.Stop]]\n"), 0o644)
	if !RepoHasHooks(dir) {
		t.Fatal("inline hooks")
	}
}

func TestTrustFolder(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	os.WriteFile(cfg, []byte("model = \"gpt\"\n[tui]\nx = 1"), 0o600)
	wt := t.TempDir()
	for i := 0; i < 2; i++ {
		if err := TrustFolder(home, wt); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(cfg)
	s := string(raw)
	if !strings.HasPrefix(s, "model = \"gpt\"\n[tui]\nx = 1\n") || strings.Count(s, "[projects."+tomlString(wt)+"]") != 1 || !strings.Contains(s, "trust_level = \"trusted\"") {
		t.Fatalf("config:\n%s", s)
	}
	if err := TrustFolder(filepath.Join(home, "missing"), wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "missing")); err == nil {
		t.Fatal("created a Codex home")
	}
}
