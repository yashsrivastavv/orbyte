package daemon

import (
	"context"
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
	s.Connections.GitHub.Connected = true
	got := s.connectionIssues(ctx)
	if len(got) != 1 || got[0].Service != "gitlab" || !strings.Contains(got[0].Text, "GitLab isn't connected") || len(got[0].Repos) != 1 {
		t.Fatalf("%+v", got)
	}
	s.Connections.GitLab.Connected = true
	if got := s.connectionIssues(ctx); len(got) != 0 {
		t.Fatalf("connected: %+v", got)
	}
	if remoteHost("ssh://git@gitlab.x.com:2222/a/b.git") != "gitlab.x.com" || remoteHost("git@github.com:a/b.git") != "github.com" {
		t.Fatal("remoteHost")
	}
}
