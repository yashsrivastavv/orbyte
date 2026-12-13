package tmux

import (
	"context"
	"fmt"
	"os/exec"
	"testing"
	"time"
)

func TestPanePIDs(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	r := Runtime{Socket: fmt.Sprintf("orbyte-pp-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", r.Socket, "kill-server").Run() })
	ctx := context.Background()
	if err := r.Create(ctx, "orbyte-m-1", t.TempDir(), nil, []string{"sh", "-c", "sleep 30"}); err != nil {
		t.Fatal(err)
	}
	pids, err := r.PanePIDs(ctx)
	if err != nil || pids["orbyte-m-1"] <= 1 {
		t.Fatalf("pane pids %v %v", pids, err)
	}
}
