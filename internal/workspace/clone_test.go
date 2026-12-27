package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloneTarget(t *testing.T) {
	root := "/data/repos"
	for raw, want := range map[string][2]string{
		"https://github.com/acme/api":                  {"https://github.com/acme/api", "/data/repos/github.com/acme/api"},
		"https://github.com/acme/api.git":              {"https://github.com/acme/api.git", "/data/repos/github.com/acme/api"},
		"git@github.com:acme/api.git":                  {"git@github.com:acme/api.git", "/data/repos/github.com/acme/api"},
		"http://gitlab.example.net/comm/services.git": {"http://gitlab.example.net/comm/services.git", "/data/repos/gitlab.example.net/comm/services"},
		"GitLab.example.com/group/sub/proj":            {"https://GitLab.example.com/group/sub/proj.git", "/data/repos/gitlab.example.com/group/sub/proj"},
		"ssh://git@gitlab.example.com:2222/g/p.git":    {"ssh://git@gitlab.example.com:2222/g/p.git", "/data/repos/gitlab.example.com/g/p"},
	} {
		url, dir, err := CloneTarget(raw, root, "")
		if err != nil || url != want[0] || filepath.ToSlash(dir) != want[1] {
			t.Errorf("%s: %q %q %v", raw, url, dir, err)
		}
	}
	if url, _, _ := CloneTarget("gitlab.example.net/comm/services", root, "http"); url != "http://gitlab.example.net/comm/services.git" {
		t.Errorf("scheme not used: %s", url)
	}
	for _, bad := range []string{"", "-uhack", "file:///etc", "/home/me/code", "github.com/acme", "https://github.com/../etc/x", "acme/api", "ext::sh -c id"} {
		if _, _, err := CloneTarget(bad, root, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCloneMakesARepositoryAndReusesIt(t *testing.T) {
	src := t.TempDir()
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", src}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	dir := filepath.Join(t.TempDir(), "host", "o", "r")
	if err := Clone(context.Background(), src, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatal("no clone")
	}
	if err := Clone(context.Background(), src, dir); err != nil {
		t.Fatal("an existing clone was not reused:", err)
	}
	bad := filepath.Join(t.TempDir(), "x")
	if err := Clone(context.Background(), filepath.Join(t.TempDir(), "missing"), bad); err == nil {
		t.Fatal("cloning a missing repository succeeded")
	} else if _, statErr := os.Stat(bad); statErr == nil {
		t.Fatal("a failed clone left a folder behind")
	} else if !strings.Contains(err.Error(), "missing") {
		t.Log(err)
	}
}
