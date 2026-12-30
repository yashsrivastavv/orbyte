package usage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

const transcript = `{"type":"user","message":{"role":"user","content":"fix it"}}
{"type":"assistant","message":{"id":"msg_1","model":"claude-opus-5-5","usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":1000,"cache_read_input_tokens":0}}}
{"type":"assistant","message":{"id":"msg_1","model":"claude-opus-5-5","usage":{"input_tokens":10,"output_tokens":40,"cache_creation_input_tokens":1000,"cache_read_input_tokens":0}}}
{"type":"assistant","message":{"id":"msg_2","model":"claude-sonnet-5-5","usage":{"input_tokens":3,"output_tokens":7,"cache_creation_input_tokens":0,"cache_read_input_tokens":1000}}}
{"type":"assistant","message":{"id":"msg_3","model":"<synthetic>","usage":{"input_tokens":0,"output_tokens":0}}}
not json
`

func TestParseCountsEachMessageOnce(t *testing.T) {
	u, err := Parse(strings.NewReader(transcript))
	if err != nil {
		t.Fatal(err)
	}
	if u.Input != 13 || u.Output != 47 || u.CacheWrite != 1000 || u.CacheRead != 1000 || u.Messages != 3 {
		t.Fatalf("usage %+v", u)
	}
	if strings.Join(u.Models, ",") != "claude-opus-5-5,claude-sonnet-5-5" {
		t.Fatalf("models %v", u.Models)
	}
}

func TestReadTranscriptStaysInsideRoot(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "projects", "x", "s.jsonl")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(transcript), 0o644)
	if u, err := ReadTranscript(root, p); err != nil || u.Output != 47 {
		t.Fatalf("%+v %v", u, err)
	}
	outside := filepath.Join(t.TempDir(), "secret.jsonl")
	os.WriteFile(outside, []byte(transcript), 0o644)
	for _, bad := range []string{outside, filepath.Join(root, "..", "etc.jsonl"), filepath.Join(root, "projects", "x", "s.txt")} {
		if _, err := ReadTranscript(root, bad); err == nil {
			t.Errorf("%s should be refused", bad)
		}
	}
	link := filepath.Join(root, "link.jsonl")
	os.Symlink(outside, link)
	if _, err := ReadTranscript(root, link); err == nil {
		t.Error("a symlink out of root should be refused")
	}
}

func TestCostAndDays(t *testing.T) {
	for _, c := range []struct {
		model string
		key   string
	}{
		{"claude-opus-5-5", "opus-5.5"}, {"claude-sonnet-4-5-20250929", "sonnet-4.5"}, {"claude-opus-4-1-20250805", "opus-4.1"},
		{"claude-haiku-4-5", "haiku-4.5"}, {"claude-sonnet-4-20250514", "sonnet-4"}, {"gpt-5", ""},
	} {
		if got := modelKey(c.model); got != c.key {
			t.Errorf("modelKey(%q) = %q, want %q", c.model, got, c.key)
		}
	}
	// Opus 5.5: $4 in, $5 cache write, $0.20 cache read, $20 out per MTok.
	if got, ok := Cost("claude-opus-5-5", 1_000_000, 1_000_000, 1_000_000, 1_000_000); !ok || got != 4+20+5+0.20 {
		t.Fatalf("opus 5.5 cost %v %v", got, ok)
	}
	// Haiku 5.5 switches tier once the prompt is over 100k tokens.
	small, _ := Cost("claude-haiku-5-5", 50_000, 0, 0, 0)
	big, _ := Cost("claude-haiku-5-5", 150_000, 0, 0, 0)
	if small != 50_000*0.10/1e6 || big != 150_000*0.50/1e6 {
		t.Fatalf("haiku tiers %v %v", small, big)
	}
	if _, ok := Cost("gpt-5", 1, 1, 0, 0); ok {
		t.Fatal("priced an unknown model")
	}
	jsonl := `{"type":"assistant","timestamp":"2026-11-30T10:00:00Z","message":{"id":"a","model":"claude-sonnet-5-5","usage":{"input_tokens":1000,"output_tokens":500,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}
{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","message":{"id":"b","model":"claude-opus-5-5","usage":{"input_tokens":2000,"output_tokens":100,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}
{"type":"assistant","timestamp":"2026-12-01T11:00:00Z","message":{"id":"c","model":"some-new-model","usage":{"input_tokens":5,"output_tokens":5}}}`
	u, err := Parse(strings.NewReader(jsonl))
	if err != nil {
		t.Fatal(err)
	}
	want := (1000*2+500*10)/1e6 + (2000*4+100*20)/1e6
	if diff := u.CostUSD - want; diff > 1e-12 || diff < -1e-12 {
		t.Fatalf("cost %v want %v", u.CostUSD, want)
	}
	if u.Unpriced != 1 || len(u.Days) != 2 || u.ByModel["claude-opus-5-5"].Tokens != 2100 || u.ByModel["claude-opus-5-5"].Messages != 1 {
		t.Fatalf("usage %+v", u)
	}
	if sum := u.Add(u); sum.CostUSD != 2*u.CostUSD || sum.ByModel["claude-sonnet-5-5"].Messages != 2 {
		t.Fatalf("add %+v", sum)
	}
}

func TestParseCodexRollout(t *testing.T) {
	in := `{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"x"}}
{"timestamp":"2026-12-01T10:00:01Z","type":"turn_context","payload":{"model":"gpt-6.2-sol","cwd":"/w"}}
{"timestamp":"2026-12-01T10:00:02Z","type":"event_msg","payload":{"type":"token_count","info":null}}
{"timestamp":"2026-12-01T10:00:03Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":50},"total_token_usage":{"input_tokens":1000}}}}
{"timestamp":"2026-12-01T10:00:04Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":2000,"cached_input_tokens":1500,"output_tokens":70}}}}
`
	u, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if u.Messages != 2 || u.Input != 900 || u.CacheRead != 2100 || u.Output != 120 || u.Unpriced != 2 {
		t.Fatalf("%+v", u)
	}
	if len(u.Models) != 1 || u.Models[0] != "gpt-6.2-sol" || u.ByModel["gpt-6.2-sol"].Tokens != 3120 {
		t.Fatalf("models %+v %+v", u.Models, u.ByModel)
	}
}

func TestComplete(t *testing.T) {
	near := func(a, b float64) bool { return a-b < 1e-3 && b-a < 1e-3 }
	// Read before daily figures were kept: one day, the model's price.
	old := domain.Usage{Input: 1000, Output: 10_000, CacheRead: 6_000_000, Messages: 10, Models: []string{"claude-sonnet-5-5"}}
	want, _ := Cost("claude-sonnet-5-5", 1000, 10_000, 0, 6_000_000)
	u, est := Complete(old, "2026-12-14")
	if !est || !near(u.CostUSD, want) || !near(u.Days["2026-12-14"].CostUSD, want) || u.Days["2026-12-14"].Tokens != 6_011_000 {
		t.Errorf("%v %+v, want %v", est, u, want)
	}
	// Recorded while the model had no price.
	was := domain.Usage{Output: 1_000_000, Messages: 2, Unpriced: 2, Models: []string{"claude-opus-5-6"},
		Days: map[string]domain.Spend{"a": {Tokens: 250_000, Messages: 1}, "b": {Tokens: 750_000, Messages: 1}}, ByModel: map[string]domain.Spend{"claude-opus-5-6": {Tokens: 1_000_000, Messages: 2}}}
	u, est = Complete(was, "x")
	if !est || !near(u.CostUSD, 20) || !near(u.Days["b"].CostUSD, 15) || u.Unpriced != 0 || was.Days["b"].CostUSD != 0 {
		t.Errorf("%v %+v (input %+v)", est, u, was)
	}
	if u, est = Complete(domain.Usage{Output: 5, Messages: 1, Unpriced: 1, Models: []string{"gpt-9"}}, "d"); est || u.CostUSD != 0 || u.Unpriced != 1 {
		t.Errorf("%v %+v", est, u)
	}
}
