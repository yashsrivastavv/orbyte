package limits

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClaudeFromStatusLine(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	dir := t.TempDir()
	in := `{"model":{"id":"x"},"rate_limits":{"five_hour":{"used_percentage":38.4,"resets_at":1800003600},"seven_day":{"used_percentage":12,"resets_at":1800400000}}}`
	l := FromStatusLine([]byte(in), now)
	if l == nil || l.FiveHour.UsedPercent != 38.4 || l.Week.UsedPercent != 12 || !l.FiveHour.ResetsAt.Equal(time.Unix(1800003600, 0)) {
		t.Fatalf("parse: %+v", l)
	}
	if err := Save(dir, l); err != nil {
		t.Fatal(err)
	}
	if got := Claude(dir, now); got == nil || got.FiveHour.UsedPercent != 38.4 {
		t.Fatalf("read back: %+v", got)
	}
	// After the 5-hour window resets its number no longer holds; the week's does.
	if got := Claude(dir, time.Unix(1800003601, 0)); got == nil || got.FiveHour != nil || got.Week == nil {
		t.Fatalf("after the reset: %+v", got)
	}
	// An API key or a gateway: no rate_limits, nothing saved.
	if FromStatusLine([]byte(`{"model":{"id":"x"},"context_window":{"used_percentage":20}}`), now) != nil {
		t.Fatal("no rate_limits should give nothing")
	}
	if Claude(t.TempDir(), now) != nil {
		t.Fatal("nothing saved should give nothing")
	}
}

func TestCodexFromSessionFiles(t *testing.T) {
	home := t.TempDir()
	day := filepath.Join(home, "sessions", "2026", "12", "12")
	os.MkdirAll(day, 0o755)
	now := time.Now()
	h, w := now.Add(time.Hour).Unix(), now.Add(5*24*time.Hour).Unix()
	sample := func(at time.Time, five, week float64) string {
		return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"primary":{"used_percent":%v,"window_minutes":300,"resets_at":%d},"secondary":{"used_percent":%v,"window_minutes":10080,"resets_at":%d}}}}`,
			at.UTC().Format("2006-01-02T15:04:05.000Z"), five, h, week, w)
	}
	os.WriteFile(filepath.Join(day, "rollout-a.jsonl"), []byte(`{"type":"session_meta"}`+"\n"+sample(now.Add(-2*time.Hour), 5, 3)+"\n"), 0o644)
	os.WriteFile(filepath.Join(day, "rollout-b.jsonl"), []byte(sample(now.Add(-time.Minute), 12, 7)+"\n"+`{"type":"event_msg","payload":{"type":"agent_message"}}`+"\n"), 0o644)
	l := Codex(home, now)
	if l == nil || l.Agent != "codex" || l.FiveHour.UsedPercent != 12 || l.Week.UsedPercent != 7 {
		t.Fatalf("codex: %+v", l)
	}
	if Codex(t.TempDir(), now) != nil {
		t.Fatal("no sessions should give nothing")
	}
}

func TestSeen(t *testing.T) {
	dir := t.TempDir()
	if LastSeen(dir) != nil {
		t.Fatal("never ran")
	}
	MarkSeen(dir, false, time.Unix(100, 0))
	if s := LastSeen(dir); s == nil || s.HasLimits || !s.At.Equal(time.Unix(100, 0)) {
		t.Fatalf("seen: %+v", s)
	}
}
