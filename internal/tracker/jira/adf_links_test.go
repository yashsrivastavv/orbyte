package jira

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestADFKeepsLinkTargets(t *testing.T) {
	raw := json.RawMessage(`{"type":"doc","content":[
 {"type":"paragraph","content":[
   {"type":"text","text":"Change the "},
   {"type":"text","text":"portfolio repo","marks":[{"type":"link","attrs":{"href":"https://github.com/yashsrivastavv/yashsportfolio"}}]},
   {"type":"text","text":" and "},
   {"type":"inlineCard","attrs":{"url":"https://github.com/acme/api/pull/3"}}]},
 {"type":"blockCard","attrs":{"url":"https://gitlab.com/acme/web"}}]}`)
	got := ADFToText(raw)
	for _, want := range []string{"portfolio repo (https://github.com/yashsrivastavv/yashsportfolio)", "https://github.com/acme/api/pull/3", "https://gitlab.com/acme/web"} {
		if !strings.Contains(got, want) {
			t.Fatalf("ADFToText = %q, missing %q", got, want)
		}
	}
}
