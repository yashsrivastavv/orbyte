package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func TestPush(t *testing.T) {
	var got *http.Request
	var body string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer ts.Close()
	n := &Notifier{NtfyURL: ts.URL + "/topic", NtfyToken: "tk"}
	n.Send(context.Background(), Note{Title: "Bolt needs you · PAY-149\n", Body: "Wants to use Bash: psql", Link: "http://phone/m/1", Urgent: true, Tag: "warning"})
	if got == nil || got.URL.Path != "/topic" || body != "Wants to use Bash: psql" {
		t.Fatalf("request %+v body %q", got, body)
	}
	if got.Header.Get("Title") != "Bolt needs you - PAY-149" || got.Header.Get("Priority") != "high" ||
		got.Header.Get("Click") != "http://phone/m/1" || got.Header.Get("Authorization") != "Bearer tk" || got.Header.Get("Tags") != "warning" {
		t.Fatalf("headers %v", got.Header)
	}
}

func TestDesktop(t *testing.T) {
	var ran []string
	n := &Notifier{Desktop: func() bool { return true }, run: func(name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, "|"))
		return nil
	}}
	n.Send(context.Background(), Note{Title: `Plan "PAY-1"`, Body: "3 tasks"})
	switch runtime.GOOS {
	case "darwin":
		if len(ran) != 1 || !strings.Contains(ran[0], `display notification "3 tasks" with title "Orbyte" subtitle "Plan \"PAY-1\""`) {
			t.Fatalf("ran %q", ran)
		}
	case "linux":
		if len(ran) != 1 || !strings.HasPrefix(ran[0], "notify-send --app-name=Orbyte") || !strings.HasSuffix(ran[0], `Plan "PAY-1"|3 tasks`) {
			t.Fatalf("ran %q", ran)
		}
	}
	off := &Notifier{Desktop: func() bool { return false }, run: func(string, ...string) error { t.Fatal("ran while off"); return nil }}
	off.Send(context.Background(), Note{Title: "x"})
}

func TestTestNotification(t *testing.T) {
	var ran []string
	n := &Notifier{Desktop: func() bool { return true }}
	n.run = func(name string, args ...string) error { ran = append(ran, name); return nil }
	got := n.Test(context.Background(), Note{Title: "t", Body: "b"})
	if got["desktop"] != "sent" || got["ntfy"] != "off" || len(ran) != 1 {
		t.Fatalf("%v %v", got, ran)
	}
	var nilN *Notifier
	if got := nilN.Test(context.Background(), Note{}); got["desktop"] != "off" {
		t.Fatalf("nil notifier %v", got)
	}
}
