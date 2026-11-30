package domain

import "testing"

func TestStatusPrecedence(t *testing.T) {
	cases := []struct {
		s    Session
		want Status
	}{
		{Session{Terminated: true, Activity: ActivityWaiting}, StatusDone},
		{Session{Activity: ActivityBlocked}, StatusNeedsInput},
		{Session{Activity: ActivityWaiting}, StatusNeedsInput},
		{Session{Activity: ActivityActive}, StatusWorking},
		{Session{Activity: ActivityIdle}, StatusIdle},
		{Session{Activity: ActivityExited}, StatusExited},
		{Session{Activity: ActivityStarting}, StatusStarting},
	}
	for _, c := range cases {
		if got := c.s.Status(); got != c.want {
			t.Errorf("%+v: got %s want %s", c.s, got, c.want)
		}
	}
}

func TestNextNameSkipsLiveNames(t *testing.T) {
	live := []Session{{Name: "Forge"}, {Name: "anvil"}, {Name: "Atlas", Terminated: true}}
	if got := NextName(RoleDev, live); got != "Atlas" {
		t.Fatalf("got %q want Atlas (terminated names are free again)", got)
	}
	if got := NextName(RoleQA, nil); got != "Sentry" {
		t.Fatalf("got %q want Sentry", got)
	}
	all := []Session{{Name: "Sentry"}, {Name: "Probe"}, {Name: "Warden"}}
	if got := NextName(RoleQA, all); got != "Sentry-2" {
		t.Fatalf("got %q want Sentry-2", got)
	}
}

func TestParseRoleAndValidateName(t *testing.T) {
	if r, err := ParseRole("QA"); err != nil || r != RoleQA {
		t.Fatalf("ParseRole(QA) = %v, %v", r, err)
	}
	if r, _ := ParseRole(""); r != RoleDev {
		t.Fatalf("empty role should default to dev, got %v", r)
	}
	if _, err := ParseRole("pm"); err == nil {
		t.Fatal("expected error for unknown role")
	}
	if _, err := ValidateName("  "); err == nil {
		t.Fatal("expected error for blank name")
	}
	if n, err := ValidateName(" Hawk "); err != nil || n != "Hawk" {
		t.Fatalf("ValidateName = %q, %v", n, err)
	}
}

func TestValidateTasks(t *testing.T) {
	ok := []PlanTask{
		{ID: "t1", Role: RoleDev, Title: "fix", Prompt: "fix it"},
		{ID: "t2", Role: RoleQA, Title: "test", Prompt: "test it", DependsOn: []string{"t1"}},
		{ID: "t3", Role: RoleReview, Title: "review", Prompt: "review it", DependsOn: []string{"t1"}},
	}
	if err := ValidateTasks(ok); err != nil {
		t.Fatal(err)
	}
	bad := map[string][]PlanTask{
		"empty":       nil,
		"dup":         {{ID: "t1", Role: RoleDev, Title: "a", Prompt: "a"}, {ID: "t1", Role: RoleDev, Title: "b", Prompt: "b"}},
		"bad id":      {{ID: "Task 1", Role: RoleDev, Title: "a", Prompt: "a"}},
		"core role":   {{ID: "t1", Role: RoleCore, Title: "a", Prompt: "a"}},
		"unknown dep": {{ID: "t1", Role: RoleDev, Title: "a", Prompt: "a", DependsOn: []string{"t9"}}},
		"qa alone":    {{ID: "t1", Role: RoleQA, Title: "a", Prompt: "a"}},
		"cycle": {{ID: "t1", Role: RoleDev, Title: "a", Prompt: "a", DependsOn: []string{"t2"}},
			{ID: "t2", Role: RoleDev, Title: "b", Prompt: "b", DependsOn: []string{"t1"}}},
	}
	for name, tasks := range bad {
		if err := ValidateTasks(tasks); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// A repository with no pipeline reaches Ready to merge once you signed off
// on the commit that is pushed; a newer push needs another sign-off.
func TestNoPipelineReadyAfterSignOff(t *testing.T) {
	s := Session{Activity: ActivityIdle, PR: &PullRequest{State: PROpen, CI: CINone, HeadSHA: "b5446fa"}}
	if s.Status() != StatusPROpen {
		t.Fatalf("before sign-off: %s", s.Status())
	}
	s.ApprovedHead = "b5446fa"
	if s.Status() != StatusPRReady {
		t.Fatalf("after sign-off: %s", s.Status())
	}
	s.PR.HeadSHA = "c0ffee1"
	if s.Status() != StatusPROpen {
		t.Fatalf("new push: %s", s.Status())
	}
	s.PR.HeadSHA, s.PR.Draft = "b5446fa", true
	if s.Status() != StatusPROpen {
		t.Fatalf("draft: %s", s.Status())
	}
	s.PR.Draft, s.PR.CI = false, CIPending
	if s.Status() != StatusCIPending {
		t.Fatalf("with a pipeline: %s", s.Status())
	}
}

func TestCommentFromOrbyteEitherCase(t *testing.T) {
	for text, want := range map[string]bool{"Orbyte: PR opened": true, "ORBYTE: started": true, "  orbyte: x": true, "Looks good": false} {
		if (IssueComment{Text: text}).FromOrbyte() != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}
