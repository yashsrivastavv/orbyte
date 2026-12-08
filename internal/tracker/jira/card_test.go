package jira

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCardADF(t *testing.T) {
	c := Card{Status: "In review", Rows: []CardRow{{Label: "Merge request", Text: "!482 Round refunds", URL: "https://g/x/-/merge_requests/482"}},
		Summary: "Rounded refunds\nAdded tests", Plan: []string{"Dev: Round"}, PlanSum: "Fix rounding", History: []string{"8 Dec 13:05 · Forge started"}}
	raw, _ := json.Marshal(c.ADF())
	doc := string(raw)
	for _, want := range []string{`"text":"Orbyte"`, `"type":"strong"`, `"href":"https://g/x/-/merge_requests/482"`, `"type":"bulletList"`,
		`"type":"orderedList"`, `"type":"expand"`, `"type":"hardBreak"`, `"text":": Fix rounding"`} {
		if !strings.Contains(doc, want) {
			t.Errorf("missing %s in %s", want, doc)
		}
	}
	if raw, _ := json.Marshal(c.adf(false)); strings.Contains(string(raw), "expand") {
		t.Error("fallback still collapses")
	}
	// The card reads back as Orbyte's own comment (it starts with "Orbyte").
	raw, _ = json.Marshal(c.ADF())
	if got := ADFToText(raw); !strings.HasPrefix(got, "Orbyte · In review") {
		t.Errorf("reads back as %q", got)
	}
}
