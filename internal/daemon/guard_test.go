package daemon

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGuard(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	h := guard(ok)
	cases := []struct {
		name, method, host, origin, ctype string
		want                              int
	}{
		{"cli get", "GET", "127.0.0.1:7733", "", "", 204},
		{"cli post", "POST", "127.0.0.1:7733", "", "application/json", 204},
		{"ui post", "POST", "127.0.0.1:7733", "http://127.0.0.1:7733", "application/json", 204},
		{"dns rebinding", "GET", "evil.example:7733", "", "", 403},
		{"other site fetch", "POST", "127.0.0.1:7733", "https://evil.example", "application/json", 403},
		{"form post without preflight", "POST", "127.0.0.1:7733", "", "text/plain", 415},
		{"empty-body kill", "POST", "localhost:7733", "", "", 415},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "/api/v1/sessions/Forge/kill", strings.NewReader("{}"))
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.ctype != "" {
			r.Header.Set("Content-Type", c.ctype)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: got %d want %d", c.name, w.Code, c.want)
		}
	}
}
