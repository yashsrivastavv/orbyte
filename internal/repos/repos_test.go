package repos

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/scm"
)

func TestMentioned(t *testing.T) {
	text := `KAN-1: Update the hero in https://github.com/yashsrivastavv/yashsportfolio/blob/main/src/Hero.tsx.
Same as github.com/YashSrivastavv/YashsPortfolio (see PR https://github.com/yashsrivastavv/yashsportfolio/pull/4).
Jira: https://yash.atlassian.net/browse/KAN-1 · site yashsrivastav.vercel.app/about
Backend: git@gitlab.example.com:payments/core/refunds.git and https://gitlab.example.com/payments/core/refunds/-/merge_requests/9
Profile: https://github.com/yashsrivastavv`
	got := Mentioned(text)
	want := []scm.Repo{
		{Host: "github.com", Path: "yashsrivastavv/yashsportfolio"},
		{Host: "gitlab.example.com", Path: "payments/core/refunds"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Mentioned = %+v, want %+v", got, want)
	}
	// A self-hosted host without "gitlab" in its name counts only when named.
	if got := Mentioned("see https://git.acme.io/team/api/-/issues/3"); len(got) != 0 {
		t.Fatalf("unknown host matched: %+v", got)
	}
	if got := Mentioned("see https://git.acme.io/team/api/-/issues/3", "git.acme.io"); len(got) != 1 || got[0].Path != "team/api" {
		t.Fatalf("named host = %+v", got)
	}
}

func repoWithRemote(t *testing.T, remote string) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "init")
	if remote != "" {
		run("remote", "add", "origin", remote)
	}
	real, _ := filepath.EvalSymlinks(dir)
	return real
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	profile := repoWithRemote(t, "git@github.com:yashsrivastavv/yashsrivastavv.git")
	portfolio := repoWithRemote(t, "https://github.com/yashsrivastavv/yashsportfolio.git")
	bare := repoWithRemote(t, "")
	known := Known(ctx, []string{profile, portfolio, bare, profile, filepath.Join(t.TempDir(), "gone")})
	if len(known) != 3 {
		t.Fatalf("known = %+v", known)
	}
	ticket := "Update the hero section of https://github.com/yashsrivastavv/yashsportfolio"

	err := Check(ctx, "KAN-1", ticket, profile, known)
	var mm *MismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("want a mismatch, got %v", err)
	}
	if !reflect.DeepEqual(mm.Suggest, []string{portfolio}) || mm.Remote != "github.com/yashsrivastavv/yashsrivastavv" ||
		!strings.Contains(err.Error(), "KAN-1 points to github.com/yashsrivastavv/yashsportfolio") {
		t.Fatalf("mismatch = %+v / %v", mm, err)
	}
	if err := Check(ctx, "KAN-1", ticket, portfolio, known); err != nil {
		t.Fatalf("right checkout refused: %v", err)
	}
	if err := Check(ctx, "KAN-2", "Fix the typo in the README", profile, known); err != nil {
		t.Fatalf("ticket without links refused: %v", err)
	}
	if err := Check(ctx, "KAN-1", ticket, bare, known); err != nil {
		t.Fatalf("checkout without a remote refused: %v", err)
	}
	// No local checkout of the wanted repo: the advice is to clone it.
	err = Check(ctx, "KAN-3", "Work on https://github.com/acme/other", profile, known)
	if err == nil || !strings.Contains(err.Error(), "Clone github.com/acme/other") {
		t.Fatalf("no-clone advice: %v", err)
	}
}
