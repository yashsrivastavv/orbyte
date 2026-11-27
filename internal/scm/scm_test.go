package scm

import (
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
)

func TestParseRemote(t *testing.T) {
	cases := map[string]Repo{
		"git@github.com:yashsrivastavv/orbyte.git":                         {"github.com", "yashsrivastavv/orbyte"},
		"https://github.com/yashsrivastavv/orbyte":                         {"github.com", "yashsrivastavv/orbyte"},
		"git@gitlab.company.com:platform/comms/communication-services.git": {"gitlab.company.com", "platform/comms/communication-services"},
		"ssh://git@gitlab.company.com:2222/team/api.git":                   {"gitlab.company.com", "team/api"},
		"https://oauth2:tok@GitLab.Company.com/team/sub/api.git":           {"gitlab.company.com", "team/sub/api"},
	}
	for in, want := range cases {
		got, err := ParseRemote(in)
		if err != nil || got != want {
			t.Errorf("%s: got %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "/srv/git/repo.git", "https://github.com/onlyowner"} {
		if _, err := ParseRemote(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestSummarizeAndSignature(t *testing.T) {
	pending := func(c domain.Check) bool { return c.Status == "running" }
	if Summarize(nil, pending) != domain.CINone {
		t.Fatal("no checks = none")
	}
	if Summarize([]domain.Check{{Status: "success"}, {Status: "running"}}, pending) != domain.CIPending {
		t.Fatal("running = pending")
	}
	if Summarize([]domain.Check{{Status: "running"}, {Status: "failed", Failed: true}}, pending) != domain.CIFailing {
		t.Fatal("any failure = failing")
	}
	pr := domain.PullRequest{CI: domain.CIFailing, HeadSHA: "abc",
		Checks: []domain.Check{{ID: "2", Name: "test", Failed: true}, {ID: "1", Name: "lint", Failed: true}, {ID: "3", Name: "build"}}}
	if sig := pr.CIFailureSignature(); sig != "abc|1:lint|2:test" {
		t.Fatalf("signature %q", sig)
	}
	if Tail("a\nb\nc\n", 2) != "b\nc" {
		t.Fatal("tail")
	}
}
