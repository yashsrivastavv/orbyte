package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
)

func TestConnectionIssuesNameMissingGitLab(t *testing.T) {
	ctx := context.Background()
	st, _ := store.OpenFile(filepath.Join(t.TempDir(), "s.json"))
	st.Create(ctx, domain.Session{ID: "a", Name: "Forge", RepoPath: "/x/communication-services", RemoteURL: "git@gitlab.infoedge.com:ccs/communication-services.git"})
	st.Create(ctx, domain.Session{ID: "b", Name: "Old", RepoPath: "/x/old", RemoteURL: "https://gitlab.com/a/old.git", Terminated: true})
	s := &Server{Sessions: session.Manager{Store: st}}
	got := s.connectionIssues(ctx)
	if len(got) != 1 || got[0].Service != "gitlab" || !strings.Contains(got[0].Text, "No code host is connected") || len(got[0].Repos) != 1 {
		t.Fatalf("%+v", got)
	}
	// GitHub signed in: a missing GitLab is no banner.
	s.Connections.GitHub.Connected = true
	if got := s.connectionIssues(ctx); len(got) != 0 {
		t.Fatalf("github connected: %+v", got)
	}
	s.Connections.GitHub.Connected, s.Connections.GitLab.Connected = false, true
	if got := s.connectionIssues(ctx); len(got) != 0 {
		t.Fatalf("gitlab connected: %+v", got)
	}
	if remoteHost("ssh://git@gitlab.x.com:2222/a/b.git") != "gitlab.x.com" || remoteHost("git@github.com:a/b.git") != "github.com" {
		t.Fatal("remoteHost")
	}
}

func TestImageFromPathCopiesOnlyPictures(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(dir, "s.json"))
	wt := filepath.Join(dir, "wt")
	st.Create(ctx, domain.Session{ID: "a", Name: "Forge", Worktree: wt, RepoPath: wt})
	s := &Server{Sessions: session.Manager{Store: st}}
	png := filepath.Join(dir, "shot.png")
	os.WriteFile(png, []byte("\x89PNG\r\n\x1a\nrest"), 0o644)
	secret := filepath.Join(dir, "notes.txt")
	os.WriteFile(secret, []byte("token=abc"), 0o644)
	x, _ := st.Get(ctx, "a")
	path, name, err := s.saveImage(ctx, x, mustRead(t, png))
	if err != nil || !strings.HasPrefix(path, filepath.Join(wt, imageDir)) || !imageName.MatchString(name) {
		t.Fatalf("%s %s %v", path, name, err)
	}
	if _, _, err := s.saveImage(ctx, x, mustRead(t, secret)); err == nil {
		t.Fatal("a text file was saved as a picture")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
