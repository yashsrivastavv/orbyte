package jira

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const adfDescription = `{"type":"doc","version":1,"content":[
 {"type":"paragraph","content":[{"type":"text","text":"Refunds split across legs lose a paisa."}]},
 {"type":"bulletList","content":[
   {"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"3 legs"}]}]},
   {"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"INR to USD"}]}]}]},
 {"type":"codeBlock","content":[{"type":"text","text":"refund(100, legs=3)"}]}]}`

func issueJSON(key, summary string) string {
	return `{"key":"` + key + `","fields":{"summary":"` + summary + `","description":` + adfDescription +
		`,"status":{"name":"To Do","statusCategory":{"key":"new"}},"issuetype":{"name":"Bug"},"priority":{"name":"High"},"labels":["orbyte"]}}`
}

func fakeJira(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "me@x.com" || pass != "tok" {
			w.WriteHeader(401)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(ts.Close)
	c, err := New(Config{BaseURL: ts.URL, Email: "me@x.com", Token: "tok"}, ts.Client())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGetFlattensDescription(t *testing.T) {
	c := fakeJira(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/api/3/issue/PAY-142" || !strings.Contains(r.URL.RawQuery, "summary") {
			t.Errorf("unexpected request %s", r.URL)
		}
		io.WriteString(w, issueJSON("PAY-142", "Currency rounding on multi-leg refunds"))
	})
	is, err := c.Get(context.Background(), "pay-142")
	if err != nil {
		t.Fatal(err)
	}
	want := "Refunds split across legs lose a paisa.\n\n- 3 legs\n- INR to USD\n\n```\nrefund(100, legs=3)\n```"
	if is.Description != want {
		t.Fatalf("description:\n%q\nwant\n%q", is.Description, want)
	}
	if is.Priority != "High" || is.StatusGroup != "new" || !strings.HasSuffix(is.URL, "/browse/PAY-142") {
		t.Fatalf("issue %+v", is)
	}
	p := is.TaskPrompt("keep the API unchanged")
	if !strings.HasPrefix(p, "Jira ticket PAY-142: Currency rounding") || !strings.Contains(p, "Additional instructions:\nkeep the API unchanged") {
		t.Fatalf("prompt:\n%s", p)
	}
}

func TestSearchStopsOnRepeatedPageToken(t *testing.T) {
	calls := 0
	c := fakeJira(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["jql"] != "labels = orbyte" {
			t.Errorf("jql %v", body["jql"])
		}
		// A buggy tenant: always the same token, never isLast.
		io.WriteString(w, `{"issues":[`+issueJSON("PAY-1", "a")+`,`+issueJSON("PAY-2", "b")+`],"nextPageToken":"same","isLast":false}`)
	})
	got, err := c.Search(context.Background(), "labels = orbyte", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || calls > 2 {
		t.Fatalf("got %d issues in %d calls; want 2 issues, at most 2 calls", len(got), calls)
	}
}

func TestAuthErrorIsReadable(t *testing.T) {
	c := fakeJira(t, func(w http.ResponseWriter, r *http.Request) {})
	c.cfg.Token = "wrong"
	_, err := c.Get(context.Background(), "PAY-1")
	if err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("got %v", err)
	}
}

func TestTransitionAndComment(t *testing.T) {
	var moved, commented string
	c := fakeJira(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/transitions"):
			io.WriteString(w, `{"transitions":[{"id":"21","name":"Start","to":{"name":"In Progress"}},{"id":"31","name":"Ship","to":{"name":"In Review"}}]}`)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/transitions"):
			var b struct{ Transition struct{ ID string } }
			_ = json.NewDecoder(r.Body).Decode(&b)
			moved = b.Transition.ID
			w.WriteHeader(204)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/comment"):
			raw, _ := io.ReadAll(r.Body)
			commented = string(raw)
			w.WriteHeader(201)
			io.WriteString(w, `{}`)
		case r.Method == "GET":
			io.WriteString(w, issueJSON("PAY-142", "x"))
		}
	})
	ctx := context.Background()
	if err := c.Transition(ctx, "PAY-142", "in review"); err != nil || moved != "31" {
		t.Fatalf("transition: %v moved=%q", err, moved)
	}
	if err := c.Transition(ctx, "PAY-142", "Done"); err == nil || !strings.Contains(err.Error(), "In Progress, In Review") {
		t.Fatalf("want helpful error, got %v", err)
	}
	if err := c.Comment(ctx, "PAY-142", "PR opened: #482\nby Forge (Dev)"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(commented, `"type":"doc"`) || !strings.Contains(commented, `"type":"hardBreak"`) {
		t.Fatalf("comment body %s", commented)
	}
}

func TestNewRejectsPlainHTTP(t *testing.T) {
	if _, err := New(Config{BaseURL: "http://example.atlassian.net", Email: "a", Token: "b"}, nil); err == nil {
		t.Fatal("plain http to a remote host must be refused")
	}
	if _, err := New(Config{}, nil); err != ErrNotConfigured {
		t.Fatalf("got %v", err)
	}
}

func TestCommentsOldestFirst(t *testing.T) {
	c := fakeJira(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/api/3/issue/PAY-7/comment" || r.URL.Query().Get("orderBy") != "-created" {
			t.Errorf("unexpected request %s", r.URL)
		}
		io.WriteString(w, `{"comments":[
 {"id":"11","author":{"displayName":"Priya"},"created":"2026-11-30T10:05:00.000+0530","body":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Expire after 24h"}]}]}},
 {"id":"10","author":{"displayName":"Yash"},"created":"2026-11-30T10:00:00.000+0530","body":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"ORBYTE: started"}]}]}}]}`)
	})
	cs, err := c.Comments(context.Background(), "PAY-7")
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].ID != "10" || !cs[0].FromORBYTE() || cs[1].Author != "Priya" || cs[1].Text != "Expire after 24h" ||
		cs[1].At.IsZero() || cs[1].FromORBYTE() {
		t.Fatalf("comments %+v", cs)
	}
}
