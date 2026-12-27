package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTrustFolder(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".claude.json")
	wt := filepath.Join(dir, "worktrees", "inaura-web", "m-b48bca")
	os.MkdirAll(wt, 0o755)

	// No config yet: Claude has never run, so leave it alone.
	if err := TrustFolder(cfg, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Fatal("must not create Claude's config")
	}

	raw, _ := json.Marshal(wt)
	key := string(raw) // a Windows path has backslashes to escape
	orig := `{
  "numStartups": 42,
  "projects": {
    "/elsewhere": {
      "allowedTools": [],
      "hasTrustDialogAccepted": false
    },
    ` + key + `: {
      "allowedTools": ["Bash(ls)"],
      "lastCost": 1.5
    }
  },
  "userID": "abcé",
  "zeta": {"nested": [1, 2, {"x": null}]}
}
`
	os.WriteFile(cfg, []byte(orig), 0o600)
	if err := TrustFolder(cfg, wt); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(cfg)
	var got struct {
		NumStartups int `json:"numStartups"`
		Projects    map[string]struct {
			AllowedTools []string `json:"allowedTools"`
			Trusted      bool     `json:"hasTrustDialogAccepted"`
			LastCost     float64  `json:"lastCost"`
		} `json:"projects"`
		UserID string `json:"userID"`
		Zeta   any    `json:"zeta"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := got.Projects[wt]
	if !p.Trusted || p.LastCost != 1.5 || len(p.AllowedTools) != 1 {
		t.Fatalf("worktree entry %+v", p)
	}
	if got.Projects["/elsewhere"].Trusted || got.NumStartups != 42 || got.UserID != "abcé" || got.Zeta == nil {
		t.Fatalf("other settings changed:\n%s", out)
	}
	// Keys stay in their order.
	s := string(out)
	if !(strings.Index(s, `"numStartups"`) < strings.Index(s, `"projects"`) && strings.Index(s, `"projects"`) < strings.Index(s, `"userID"`) &&
		strings.Index(s, `"/elsewhere"`) < strings.Index(s, key)) {
		t.Fatalf("order changed:\n%s", s)
	}
	if fi, _ := os.Stat(cfg); fi.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Fatalf("mode %v", fi.Mode())
	}

	// A second call changes nothing; a new folder is added.
	before, _ := os.Stat(cfg)
	if err := TrustFolder(cfg, wt); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(cfg); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("rewrote the config with nothing to change")
	}
	other := filepath.Join(dir, "worktrees", "inaura-web", "m-new")
	os.MkdirAll(other, 0o755)
	if err := TrustFolder(cfg, other); err != nil {
		t.Fatal(err)
	}
	out, _ = os.ReadFile(cfg)
	raw, _ = json.Marshal(other)
	if !strings.Contains(string(out), string(raw)+`: {`) {
		t.Fatalf("new folder not trusted:\n%s", out)
	}

	// A broken config is reported, not overwritten.
	os.WriteFile(cfg, []byte("{not json"), 0o600)
	if err := TrustFolder(cfg, wt); err == nil {
		t.Fatal("broken config accepted")
	}
	if b, _ := os.ReadFile(cfg); string(b) != "{not json" {
		t.Fatal("broken config overwritten")
	}
}
