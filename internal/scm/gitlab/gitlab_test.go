package gitlab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/scm"
)

// A self-hosted instance under a path prefix, with nested groups.
func TestSelfHostedMergeRequestFlow(t *testing.T) {
	var created map[string]any
	mrExists := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "glpat-x" {
			w.WriteHeader(401)
			return
		}
		p := r.URL.EscapedPath()
		const proj = "/gitlab/api/v4/projects/platform%2Fcomms%2Fapi"
		switch {
		case r.Method == "GET" && p == proj+"/merge_requests":
			if r.URL.Query().Get("source_branch") != "orbyte/m-1" {
				t.Errorf("source_branch %q", r.URL.Query().Get("source_branch"))
			}
			if mrExists {
				io.WriteString(w, `[{"iid":7}]`)
			} else {
				io.WriteString(w, `[]`)
			}
		case r.Method == "POST" && p == proj+"/merge_requests":
			_ = json.NewDecoder(r.Body).Decode(&created)
			mrExists = true
			io.WriteString(w, `{"iid":7}`)
		case p == proj+"/merge_requests/7":
			io.WriteString(w, `{"iid":7,"web_url":"https://g/mr/7","title":"Draft: PAY-142: fix","state":"opened","draft":true,"sha":"abc","head_pipeline":{"id":99,"status":"failed"}}`)
		case p == proj+"/pipelines/99/jobs":
			io.WriteString(w, `[{"id":501,"name":"unit","stage":"test","status":"failed","web_url":"https://g/j/501"},
			  {"id":502,"name":"lint","stage":"test","status":"failed","allow_failure":true},
			  {"id":503,"name":"build","stage":"build","status":"success"}]`)
		case p == proj+"/jobs/501/trace":
			io.WriteString(w, "section_start:1:step_script\r\x1b[0K\x1b[32;1m$ go test ./...\x1b[0;m\n--- FAIL: TestRefund (0.00s)\n    refund_test.go:42: got 33.33 want 33.34\nFAIL\n")
		default:
			t.Errorf("unexpected %s %s", r.Method, p)
			w.WriteHeader(404)
		}
	}))
	defer ts.Close()

	p, err := New(Config{BaseURL: ts.URL + "/gitlab/", Token: "glpat-x"}, ts.Client())
	if err != nil {
		t.Fatal(err)
	}
	repo := scm.Repo{Host: "127.0.0.1", Path: "platform/comms/api"}
	if !p.Handles("127.0.0.1") || p.Handles("gitlab.com") {
		t.Fatal("Handles should match only the configured instance")
	}
	ctx := context.Background()
	if _, err := p.FindPR(ctx, repo, "orbyte/m-1"); err != scm.ErrNoPR {
		t.Fatalf("want ErrNoPR, got %v", err)
	}
	mr, err := p.OpenPR(ctx, repo, scm.OpenRequest{Head: "orbyte/m-1", Base: "main", Title: "PAY-142: fix", Body: "b", Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	if created["title"] != "Draft: PAY-142: fix" || created["target_branch"] != "main" {
		t.Fatalf("create body %v", created)
	}
	if mr.Number != 7 || mr.State != domain.PROpen || !mr.Draft || mr.CI != domain.CIFailing {
		t.Fatalf("mr %+v", mr)
	}
	failed := mr.FailedChecks()
	if len(failed) != 1 || failed[0].Name != "test:unit" {
		t.Fatalf("allow_failure jobs must not count: %+v", failed)
	}
	tail := p.LogTail(ctx, repo, failed[0], 3)
	if strings.Contains(tail, "\x1b") || !strings.Contains(tail, "got 33.33 want 33.34") || strings.Contains(tail, "go test") {
		t.Fatalf("log tail not cleaned or not tailed:\n%q", tail)
	}
	// Opening again returns the existing MR instead of creating a duplicate.
	created = nil
	if again, err := p.OpenPR(ctx, repo, scm.OpenRequest{Head: "orbyte/m-1", Base: "main", Title: "x"}); err != nil || again.Number != 7 || created != nil {
		t.Fatalf("reopen: %v %+v created=%v", err, again, created)
	}
}

func TestNeedsToken(t *testing.T) {
	if _, err := New(Config{BaseURL: "https://gitlab.example.com"}, nil); err == nil {
		t.Fatal("expected error without token")
	}
}

func TestReviewDiscussions(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[
		 {"id":"d1","notes":[{"id":1,"body":"assigned to @yash","system":true}]},
		 {"id":"d2","notes":[{"id":2,"body":"Off by one here","resolvable":true,"resolved":false,"author":{"username":"priya"},"position":{"new_path":"refund.go","new_line":42}}]},
		 {"id":"d3","notes":[{"id":3,"body":"fixed already","resolvable":true,"resolved":true}]},
		 {"id":"d4","notes":[{"id":4,"body":"thanks!","resolvable":false}]},
		 {"id":"d5","individual_note":true,"notes":[{"id":5,"body":"Please also handle 0 legs","resolvable":false,"author":{"username":"yash"}}]}]`)
	}))
	defer ts.Close()
	p, _ := New(Config{BaseURL: ts.URL, Token: "t"}, ts.Client())
	got, err := p.ReviewComments(context.Background(), scm.Repo{Host: "x", Path: "a/b"}, 7)
	if err != nil || len(got) != 2 || got[0].Path != "refund.go" || got[0].Line != 42 || got[0].Author != "priya" || got[1].Body != "Please also handle 0 legs" {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestResolveThread(t *testing.T) {
	var got string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.RequestURI()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ts.Close()
	p, _ := New(Config{BaseURL: ts.URL, Token: "t"}, ts.Client())
	err := p.ResolveThread(context.Background(), scm.Repo{Host: "h", Path: "acme/api"}, domain.PullRequest{Number: 7}, "abc123")
	if err != nil || got != "PUT /api/v4/projects/acme%2Fapi/merge_requests/7/discussions/abc123?resolved=true" {
		t.Fatalf("%v %q", err, got)
	}
}
