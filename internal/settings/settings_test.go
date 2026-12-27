package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestShellWinsOverFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the repository paths in it are Unix ones")
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st.WithEnv(env(map[string]string{"ORBYTE_MODEL_REVIEW": "haiku"}))
	n, yes := 3, true
	f := File{MaxAgents: &n, AutoReview: &yes, Models: map[string]string{"": "sonnet", "review": "opus"},
		Jira: Jira{URL: "https://acme.atlassian.net"}, Repos: map[string]Repo{"/code/pay": {BaseBranch: "develop", SkipQA: true}}}
	if err := st.Save(f); err != nil {
		t.Fatal(err)
	}
	if st.MaxAgents() != 3 || !st.AutoReview() || st.CoreAutostart() {
		t.Fatalf("file values not applied: %d %v %v", st.MaxAgents(), st.AutoReview(), st.CoreAutostart())
	}
	if st.Model("dev") != "sonnet" || st.Model("review") != "haiku" {
		t.Fatalf("models: dev %q review %q", st.Model("dev"), st.Model("review"))
	}
	if st.Value("jira.url", "") != "https://acme.atlassian.net" || st.Value("jira.jql", "def") != "def" {
		t.Fatal("jira values")
	}
	if r := st.Repo("/code/pay/"); r.BaseBranch != "develop" || !r.SkipQA {
		t.Fatalf("repo %+v", r)
	}
	if name, ok := st.FromShell("model.review"); !ok || name != "ORBYTE_MODEL_REVIEW" {
		t.Fatal("shell setting not reported")
	}
	// Reopening reads the same file; it is private to the user.
	again, _ := Open(path)
	if again.MaxAgents() != 3 {
		t.Fatal("not persisted")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
}

func TestValidate(t *testing.T) {
	bad := -1
	for _, f := range []File{
		{MaxAgents: &bad},
		{Models: map[string]string{"dev": "--dangerously-skip-permissions"}},
		{Models: map[string]string{"pm": "opus"}},
		{Jira: Jira{URL: "acme.atlassian.net"}},
		{Repos: map[string]Repo{"relative/path": {}}},
		{Repos: map[string]Repo{"/a": {BaseBranch: "-x"}}},
	} {
		if f.Validate() == nil {
			t.Errorf("accepted %+v", f)
		}
	}
}
