package term

import (
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestLaunch(t *testing.T) {
	t.Setenv("ORBYTE_GEMINI_CMD", "/opt/gemini")
	t.Setenv("ORBYTE_OPENCODE_CMD", "/opt/opencode --log-level warn")
	gem, _ := For(domain.AgentGemini)
	argv, first := gem.Launch(LaunchConfig{Name: "Forge", Role: domain.RoleDev, Prompt: "Fix NCS-1"})
	if argv[0] != "/opt/gemini" || argv[1] != "-i" || first != "" || !strings.Contains(argv[2], "Your task:\nFix NCS-1") || !strings.Contains(argv[2], "You are running in Gemini CLI") {
		t.Fatalf("gemini: %q %q", argv, first)
	}
	oc, _ := For(domain.AgentOpenCode)
	argv, first = oc.Launch(LaunchConfig{Name: "Forge", Role: domain.RoleDev, Prompt: "Fix NCS-1"})
	if strings.Join(argv, " ") != "/opt/opencode --log-level warn" || !strings.HasSuffix(first, "Your task:\nFix NCS-1") {
		t.Fatalf("opencode: %q %q", argv, first)
	}
	if !strings.Contains(first, "Forge") || !strings.Contains(first, "orbyte") {
		t.Fatalf("the role (name, how to use orbyte) comes first: %q", first[:200])
	}
	argv, first = oc.Launch(LaunchConfig{Name: "Forge", Role: domain.RoleDev, Continue: true})
	if argv[len(argv)-1] != "--continue" || first != "" {
		t.Fatalf("continue: %q %q", argv, first)
	}
	if !oc.Found() {
		t.Fatal("ORBYTE_OPENCODE_CMD set counts as installed")
	}
	for _, s := range Specs {
		if !domain.IsTerminalAgent(s.ID) || s.Install == "" || s.Needs == "" || len(s.Bins) == 0 {
			t.Fatalf("incomplete spec %+v", s)
		}
	}
}
