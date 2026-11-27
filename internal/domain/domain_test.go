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
