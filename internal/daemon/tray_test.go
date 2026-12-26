package daemon

import (
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestTrayView(t *testing.T) {
	v := trayView([]domain.Session{
		{ID: "c", Name: "Core", Role: domain.RoleCore, Activity: domain.ActivityActive},
		{ID: "a", Name: "Forge", Role: domain.RoleDev, Activity: domain.ActivityBlocked, Menu: &domain.Asking{Question: "Which branch?"}},
		{ID: "b", Name: "Anvil", Role: domain.RoleDev, Activity: domain.ActivityBlocked, Attention: "Wants to use Bash: ls", Menu: &domain.Asking{Question: "Do you want to proceed?", Body: "ls"}},
		{ID: "d", Name: "Bolt", Role: domain.RoleDev, Activity: domain.ActivityActive, Terminated: true},
	})
	if v.Running != 2 || v.Working != 1 || len(v.Needs) != 2 || v.Needs[0].Text != "Which branch?" || v.Needs[1].Text != "Wants to use Bash: ls" {
		t.Fatalf("%+v", v)
	}
}
