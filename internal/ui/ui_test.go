package ui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServesAppWithCSP(t *testing.T) {
	h := Handler()
	for path, want := range map[string]string{"/": "<title>Orbyte</title>", "/app.js": "EventSource", "/app.css": "--core", "/logo.svg": "<svg"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d, missing %q", path, w.Code, want)
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") {
			t.Errorf("%s: no CSP", path)
		}
	}
}

func TestNoHTMLInjectionSinks(t *testing.T) {
	for _, name := range []string{"app.js", "review.js"} {
		raw, err := files.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval("} {
			if strings.Contains(string(raw), sink) {
				t.Errorf("%s uses %s; insert daemon data as text only", name, sink)
			}
		}
	}
}

func TestAgentIcon(t *testing.T) {
	if icon, dark := AgentIcon("claude"); icon != "/agents/claude.svg" || dark != "" {
		t.Fatalf("claude: %q %q", icon, dark)
	}
	if icon, dark := AgentIcon("nope"); icon != "" || dark != "" {
		t.Fatalf("none: %q %q", icon, dark)
	}
}
