package scm

import "testing"

func TestPRLinks(t *testing.T) {
	text := `make the changes on https://gitlab.infoedge.com/communicationsystem/communication-services/-/merge_requests/482, and see
https://github.com/acme/api/pull/12/files and http://git.local:8443/a/b/c/-/merge_requests/3.`
	got := PRLinks(text)
	want := []PRLink{
		{Repo{"gitlab.infoedge.com", "communicationsystem/communication-services"}, 482, ""},
		{Repo{"github.com", "acme/api"}, 12, ""},
		{Repo{"git.local", "a/b/c"}, 3, ""},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i].Repo != want[i].Repo || got[i].Number != want[i].Number {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if l := PRLinks("https://github.com/acme/pull/1 and https://github.com/acme/api/issues/4"); len(l) != 0 {
		t.Fatalf("not PR links: %+v", l)
	}
	if !SameRepo(Repo{"GitLab.infoedge.com", "CommunicationSystem/communication-services"}, got[0].Repo) {
		t.Fatal("SameRepo is case-sensitive")
	}
}
