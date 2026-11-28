package github

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/scm"
)

func TestPullRequestFlow(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghp_x" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.URL.Path == "/repos/acme/api/pulls" && r.Method == "GET":
			if r.URL.Query().Get("head") != "acme:orbyte/m-1" {
				t.Errorf("head %q", r.URL.Query().Get("head"))
			}
			io.WriteString(w, `[{"number":482}]`)
		case r.URL.Path == "/repos/acme/api/pulls/482":
			io.WriteString(w, `{"number":482,"html_url":"https://github.com/acme/api/pull/482","title":"PAY-139","state":"open","head":{"sha":"def"}}`)
		case r.URL.Path == "/repos/acme/api/commits/def/check-runs":
			io.WriteString(w, `{"check_runs":[
			 {"id":11,"name":"test","status":"completed","conclusion":"failure","html_url":"https://x/11"},
			 {"id":12,"name":"deploy-preview","status":"completed","conclusion":"cancelled"},
			 {"id":13,"name":"lint","status":"in_progress"}]}`)
		case r.URL.Path == "/repos/acme/api/actions/jobs/11/logs":
			io.WriteString(w, "2026-11-28T00:00:00Z ##[group]Run go test\nok pkg/a\n--- FAIL: TestLedger\nexit status 1\n")
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer ts.Close()
	p, err := New(Config{APIURL: ts.URL, Token: "ghp_x"}, ts.Client())
	if err != nil {
		t.Fatal(err)
	}
	repo := scm.Repo{Host: "127.0.0.1", Path: "acme/api"}
	pr, err := p.FindPR(context.Background(), repo, "orbyte/m-1")
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 482 || pr.State != domain.PROpen || pr.CI != domain.CIFailing {
		t.Fatalf("pr %+v", pr)
	}
	failed := pr.FailedChecks()
	if len(failed) != 1 || failed[0].Name != "test" {
		t.Fatalf("cancelled checks must not count as failures: %+v", failed)
	}
	if tail := p.LogTail(context.Background(), repo, failed[0], 2); tail != "--- FAIL: TestLedger\nexit status 1" {
		t.Fatalf("tail %q", tail)
	}
}

func TestHostMapping(t *testing.T) {
	p, _ := New(Config{Token: "x"}, nil)
	if !p.Handles("github.com") || p.Handles("gitlab.com") {
		t.Fatal("public GitHub should handle github.com only")
	}
	ghe, _ := New(Config{APIURL: "https://ghe.acme.io/api/v3", Token: "x"}, nil)
	if !ghe.Handles("ghe.acme.io") {
		t.Fatal("GitHub Enterprise host")
	}
	if _, err := New(Config{}, nil); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatal("token required")
	}
}

const threadsJSON = `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[
 {"id":"T1","isResolved":false,"path":"a.go","line":3,"comments":{"nodes":[{"databaseId":5,"body":"rename this","author":{"login":"priya","__typename":"User"}}]}},
 {"id":"T2","isResolved":true,"path":"b.go","line":9,"comments":{"nodes":[{"databaseId":8,"body":"done already","author":{"login":"priya","__typename":"User"}}]}}]}}}}}`

func TestReviewComments(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/graphql":
			io.WriteString(w, threadsJSON)
		case strings.Contains(r.URL.Path, "/issues/"):
			io.WriteString(w, `[{"id":6,"body":"Please also handle 0 legs","user":{"login":"yash","type":"User"}},{"id":7,"body":"Coverage 81%","user":{"login":"codecov[bot]","type":"Bot"}}]`)
		case strings.HasSuffix(r.URL.Path, "/comments"):
			io.WriteString(w, `[{"id":5,"body":"rename this","path":"a.go","line":3,"user":{"login":"priya"}}]`)
		case strings.HasSuffix(r.URL.Path, "/reviews"):
			io.WriteString(w, `[{"id":8,"body":"","state":"APPROVED"},{"id":9,"body":"Needs tests","state":"CHANGES_REQUESTED","user":{"login":"priya"}}]`)
		}
	}))
	defer ts.Close()
	p, _ := New(Config{APIURL: ts.URL, Token: "t"}, ts.Client())
	got, err := p.ReviewComments(context.Background(), scm.Repo{Path: "acme/api"}, 1)
	if err != nil || len(got) != 3 || got[0].ID != "review-9" || got[1].ID != "issuecomment-6" || got[2].Path != "a.go" || got[2].Thread != "T1" {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestReplyAndSkipOwnReplies(t *testing.T) {
	var posted []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/graphql" {
			io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"T1","isResolved":false,"path":"a.py","line":18,"comments":{"nodes":[{"databaseId":5,"body":"what is this file?","author":{"login":"yash"}},{"databaseId":7,"body":"It renders.\n<!-- orbyte-reply -->","author":{"login":"yash"}}]}}]}}}}}`)
			return
		}
		if r.Method == "POST" {
			b, _ := io.ReadAll(r.Body)
			posted = append(posted, r.URL.Path+" "+string(b))
			io.WriteString(w, `{}`)
			return
		}
		switch {
		case strings.Contains(r.URL.Path, "/issues/"):
			io.WriteString(w, `[{"id":6,"body":"Answer\n<!-- orbyte-reply -->","user":{"login":"yash"}}]`)
		case strings.HasSuffix(r.URL.Path, "/comments"):
			io.WriteString(w, `[{"id":5,"body":"what is this file?","path":"a.py","line":18,"user":{"login":"yash"}}]`)
		default:
			io.WriteString(w, `[]`)
		}
	}))
	defer ts.Close()
	p, _ := New(Config{APIURL: ts.URL, Token: "t"}, ts.Client())
	repo := scm.Repo{Path: "acme/api"}
	got, _ := p.ReviewComments(context.Background(), repo, 1)
	if len(got) != 1 || got[0].ID != "comment-5" {
		t.Fatalf("own replies must be skipped: %+v", got)
	}
	_ = p.Reply(context.Background(), repo, 1, got[0], "It renders the portrait.")
	_ = p.Reply(context.Background(), repo, 1, domain.ReviewComment{ID: "issuecomment-9", Author: "yash"}, "Done.")
	if len(posted) != 2 || !strings.HasPrefix(posted[0], "/repos/acme/api/pulls/1/comments/5/replies ") ||
		!strings.HasPrefix(posted[1], "/repos/acme/api/issues/1/comments ") || !strings.Contains(posted[1], "@yash Done.") {
		t.Fatalf("posted %v", posted)
	}
}

func TestCommentFallsBackAndResolve(t *testing.T) {
	var calls []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, r.URL.Path+" "+string(b))
		if strings.HasSuffix(r.URL.Path, "/pulls/3/comments") {
			w.WriteHeader(422)
			io.WriteString(w, `{"message":"line must be part of the diff"}`)
			return
		}
		io.WriteString(w, `{}`)
	}))
	defer ts.Close()
	p, _ := New(Config{APIURL: ts.URL, Token: "t"}, ts.Client())
	repo := scm.Repo{Path: "acme/api"}
	if err := p.Comment(context.Background(), repo, domain.PullRequest{Number: 3, HeadSHA: "abc"}, "a.go", 40, "guard zero"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !strings.Contains(calls[1], "/issues/3/comments") || !strings.Contains(calls[1], "a.go:40") {
		t.Fatalf("calls %v", calls)
	}
	if err := p.Resolve(context.Background(), repo, 3, domain.ReviewComment{Thread: "T1"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(calls[2], "/graphql ") || !strings.Contains(calls[2], "resolveReviewThread") || !strings.Contains(calls[2], `"T1"`) {
		t.Fatalf("resolve call %s", calls[2])
	}
}
