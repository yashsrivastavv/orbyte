package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/agent/claudecode"
	"github.com/yashsrivastavv/orbyte/internal/client"
	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/settings"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/ui"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

func phoneDo(t *testing.T, c *http.Client, method, url string, body any, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestPhoneApp(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), PhoneDir: data,
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}}}
	bolt := domain.Session{ID: "b1", Name: "Bolt", Role: domain.RoleDev, Mission: "PAY-149", Prompt: "Paginate the export",
		Activity: domain.ActivityBlocked, Attention: "Wants to use Bash: psql -c 'select 1'", ActivityAt: time.Now(), CreatedAt: time.Now()}
	st.Create(ctx, bolt)
	st.CreatePlan(ctx, domain.Plan{Key: "PAY-151", Summary: "Idempotency keys", Status: domain.PlanProposed, RepoPath: "/x/payments-api",
		Tasks: []domain.PlanTask{{ID: "t1", Role: domain.RoleDev, Title: "Keys"}}})
	ts := httptest.NewServer(srv.PhoneHandler(ui.PhoneHandler()))
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	phone := &http.Client{Jar: jar}

	// The app itself loads without pairing; its API does not.
	if resp, _ := phone.Get(ts.URL + "/m/b1"); resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("app page: %d %v", resp.StatusCode, resp.Header)
	}
	if code, _ := phoneDo(t, phone, "GET", ts.URL+"/api/state", nil, nil); code != 401 {
		t.Fatalf("unpaired state: %d", code)
	}

	// No pairing code yet, then a wrong one, then the right one.
	if code, _ := phoneDo(t, phone, "POST", ts.URL+"/pair", map[string]string{"code": "AAAA-BBBB"}, nil); code != 403 {
		t.Fatalf("pair without a code: %d", code)
	}
	pairing, _ := srv.NewPairing()
	if code, out := phoneDo(t, phone, "POST", ts.URL+"/pair", map[string]string{"code": "WRONG-123"}, nil); code != 403 || !strings.Contains(out["error"].(string), "not right") {
		t.Fatalf("wrong code: %d %v", code, out)
	}
	// A page on another site cannot pair (or act).
	if code, _ := phoneDo(t, phone, "POST", ts.URL+"/pair", map[string]string{"code": pairing}, map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("cross-origin pair: %d", code)
	}
	if code, _ := phoneDo(t, phone, "POST", ts.URL+"/pair", map[string]string{"code": strings.ToLower(pairing), "name": "iPhone"}, nil); code != 200 {
		t.Fatalf("pair: %d", code)
	}
	// The code is single-use.
	other := &http.Client{}
	if code, _ := phoneDo(t, other, "POST", ts.URL+"/pair", map[string]string{"code": pairing}, nil); code != 403 {
		t.Fatalf("code reused: %d", code)
	}

	code, state := phoneDo(t, phone, "GET", ts.URL+"/api/state", nil, nil)
	needs, _ := state["needs"].([]any)
	if code != 200 || len(needs) != 2 {
		t.Fatalf("state %d %v", code, state)
	}
	kinds := needs[0].(map[string]any)["kind"].(string) + "," + needs[1].(map[string]any)["kind"].(string)
	if !strings.Contains(kinds, "plan") || !strings.Contains(kinds, "permission") {
		t.Fatalf("needs kinds %s", kinds)
	}
	if code, m := phoneDo(t, phone, "GET", ts.URL+"/api/missions/b1", nil, nil); code != 200 || m["title"] != "Paginate the export" {
		t.Fatalf("mission %d %v", code, m)
	}
	if code, _ := phoneDo(t, phone, "POST", ts.URL+"/api/missions/b1/answer", map[string]string{"choice": "rm -rf"}, nil); code != 400 {
		t.Fatalf("unknown answer accepted: %d", code)
	}
	if code, _ := phoneDo(t, phone, "POST", ts.URL+"/api/missions/b1/send", map[string]string{"text": "hi"}, map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("cross-origin send: %d", code)
	}

	// The iPhone app gets the token to keep in its Keychain.
	pairing, _ = srv.NewPairing()
	code, out := phoneDo(t, &http.Client{}, "POST", ts.URL+"/pair", map[string]string{"code": pairing, "name": "Yash's iPhone", "client": "ios"}, nil)
	if code != 200 || out["cookie"] != "orbyte_phone" || len(out["token"].(string)) < 40 {
		t.Fatalf("ios pair: %d %v", code, out)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/state", nil)
	req.AddCookie(&http.Cookie{Name: "orbyte_phone", Value: out["token"].(string)})
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("ios token rejected: %v %v", resp, err)
	}

	// Unpairing locks the phone out.
	devs := srv.PhoneDevices()
	if len(devs) != 2 || devs[0].Name != "iPhone" || devs[0].Hash != "" {
		t.Fatalf("devices %+v", devs)
	}
	if err := srv.RemovePhone(devs[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := phoneDo(t, phone, "GET", ts.URL+"/api/state", nil, nil); code != 401 {
		t.Fatalf("removed phone still in: %d", code)
	}

	// Five wrong guesses spend a code.
	pairing, _ = srv.NewPairing()
	for i := 0; i < 5; i++ {
		phoneDo(t, other, "POST", ts.URL+"/pair", map[string]string{"code": "XXXX-XXXX"}, nil)
	}
	if code, _ := phoneDo(t, other, "POST", ts.URL+"/pair", map[string]string{"code": pairing}, nil); code != 403 {
		t.Fatalf("code survived 5 wrong guesses: %d", code)
	}
}

// Settings turns the phone app on and off at once, without a restart.
func TestPhoneOnOffWithoutRestart(t *testing.T) {
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	prefs, _ := settings.Open(filepath.Join(data, "settings.json"))
	prefs.WithEnv(func(string) (string, bool) { return "", false })
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), PhoneDir: data,
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}, Settings: prefs}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.StartPhone(ctx, "", ui.PhoneHandler())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	code, info := phoneDo(t, ts.Client(), "POST", ts.URL+"/api/v1/phone/enable", map[string]string{"addr": addr}, nil)
	if code != 200 || info["listening"] != true || info["url"] != "http://"+addr {
		t.Fatalf("enable: %d %v", code, info)
	}
	if resp, err := http.Get("http://" + addr + "/"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("phone app not served: %v %v", resp, err)
	}
	if prefs.File().Remote.Addr != addr {
		t.Fatal("the address was not saved")
	}
	code, pair := phoneDo(t, ts.Client(), "POST", ts.URL+"/api/v1/phone/pair", map[string]string{}, nil)
	if code != 200 || !strings.HasPrefix(pair["qr"].(string), "<svg") || !strings.HasPrefix(pair["url"].(string), "http://"+addr+"/pair?code=") {
		t.Fatalf("pair: %d %v", code, pair)
	}
	if code, _ := phoneDo(t, ts.Client(), "POST", ts.URL+"/api/v1/phone/enable", map[string]string{"addr": "0.0.0.0:7734"}, nil); code != 400 {
		t.Fatalf("every-network address accepted: %d", code)
	}
	if code, info := phoneDo(t, ts.Client(), "POST", ts.URL+"/api/v1/phone/disable", map[string]string{}, nil); code != 200 || info["listening"] != false {
		t.Fatalf("disable: %d %v", code, info)
	}
	if _, err := http.Get("http://" + addr + "/"); err == nil {
		t.Fatal("still listening after turning off")
	}
}

func TestPhonePRs(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), PhoneDir: data,
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st}}}
	now := time.Now()
	open := &domain.PullRequest{Provider: "github", Number: 1730, URL: "https://gh/x/pull/1730", Title: "Reply ids",
		State: domain.PROpen, CI: domain.CIPassing, ObservedAt: now.Add(-time.Hour)}
	st.Create(ctx, domain.Session{ID: "d1", Name: "Forge", Role: domain.RoleDev, RepoPath: "/code/communication-services",
		Branch: "orbyte/forge", PR: open, CreatedAt: now})
	// The reviewer of the same PR saw newer facts.
	newer := *open
	newer.CI, newer.ObservedAt = domain.CIFailing, now
	st.Create(ctx, domain.Session{ID: "r1", Name: "Lens", Role: domain.RoleReview, RepoPath: "/code/communication-services", PR: &newer, CreatedAt: now})
	st.Create(ctx, domain.Session{ID: "d2", Name: "Bolt", Role: domain.RoleDev, RepoPath: "/code/url-shortener", Archived: true, CreatedAt: now,
		PR: &domain.PullRequest{Provider: "gitlab", Number: 12, URL: "https://gl/x/-/merge_requests/12", Title: "Shorter ids",
			State: domain.PRMerged, ObservedAt: now.Add(-48 * time.Hour)}})
	st.Create(ctx, domain.Session{ID: "d3", Name: "Anvil", Role: domain.RoleDev, CreatedAt: now})

	ts := httptest.NewServer(srv.PhoneHandler(ui.PhoneHandler()))
	defer ts.Close()
	if code, _ := phoneDo(t, &http.Client{}, "GET", ts.URL+"/api/prs", nil, nil); code != 401 {
		t.Fatalf("unpaired prs: %d", code)
	}
	jar, _ := cookiejar.New(nil)
	phone := &http.Client{Jar: jar}
	pairing, _ := srv.NewPairing()
	if code, _ := phoneDo(t, phone, "POST", ts.URL+"/pair", map[string]string{"code": pairing, "name": "iPhone"}, nil); code != 200 {
		t.Fatalf("pair: %d", code)
	}
	code, out := phoneDo(t, phone, "GET", ts.URL+"/api/prs", nil, nil)
	prs, _ := out["prs"].([]any)
	if code != 200 || len(prs) != 2 {
		t.Fatalf("prs %d %v", code, out)
	}
	first, second := prs[0].(map[string]any), prs[1].(map[string]any)
	if first["number"].(float64) != 1730 || first["agent"] != "Forge" || first["ci"] != "failing" ||
		first["repo"] != "communication-services" || first["branch"] != "orbyte/forge" || first["live"] != true {
		t.Fatalf("open PR %v", first)
	}
	if second["state"] != "merged" || second["provider"] != "gitlab" || second["live"] != false || second["repo"] != "url-shortener" {
		t.Fatalf("merged MR %v", second)
	}
	_, state := phoneDo(t, phone, "GET", ts.URL+"/api/state", nil, nil)
	for _, a := range state["crew"].([]any) {
		if m := a.(map[string]any); m["name"] == "Forge" && m["repo"] != "communication-services" {
			t.Fatalf("crew repo %v", m)
		}
	}
}

// Claude Code's menus before an agent runs (folder trust...) show up as
// "needs you", answerable from the app and the phone, instead of an agent
// stuck at "Starting".
func TestStartupMenuNeedsYou(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	ctx := context.Background()
	data := t.TempDir()
	st, _ := store.OpenFile(filepath.Join(data, "s.json"))
	rt := tmux.Runtime{Socket: fmt.Sprintf("orbyte-menu-%d", time.Now().UnixNano())}
	t.Cleanup(func() { exec.Command("tmux", "-L", rt.Socket, "kill-server").Run() })
	// A stand-in for Claude Code: the trust menu, then (after Enter) it scrolls
	// up out of view, still in the scrollback, as Claude's own screen does.
	fake := `printf '\n Do you trust the files in this folder?\n\n /x/worktree\n\n ❯ 1. Yes, proceed\n   2. No, exit\n\n Enter to confirm · Esc to exit\n'; read -rsn1 k; for i in $(seq 1 80); do echo; done; echo "chose ${k:-enter}"; exec cat`
	var trusted []string
	srv := &daemon.Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), PhoneDir: data,
		Sessions: session.Manager{Store: st, Lifecycle: lifecycle.Manager{Store: st},
			Worktrees: workspace.Manager{Root: filepath.Join(data, "wt")}, Runtime: rt,
			Agent: claudecode.Adapter{Command: []string{"bash", "-c", fake}}, OrbyteBin: "/x/orbyte",
			TrustFolder: func(dir string) error { trusted = append(trusted, dir); return nil }}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c := client.Client{Base: ts.URL, HTTP: ts.Client()}
	forge, err := c.Spawn(ctx, client.SpawnRequest{Repo: gitRepo(t), Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(trusted) != 1 || trusted[0] != forge.Worktree {
		t.Fatalf("worktree not trusted before start: %v", trusted)
	}
	var s daemon.SessionDTO
	for i := 0; i < 60; i++ {
		srv.Reap(ctx)
		if s, _ = c.Get(ctx, string(forge.ID)); s.Asking != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if s.Asking == nil || s.Status != domain.StatusNeedsInput || s.Asking.Question != "Do you trust the files in this folder?" ||
		len(s.Asking.Options) != 2 || s.Attention != "Claude Code asks: Do you trust the files in this folder?" {
		t.Fatalf("menu not seen: %+v %s %q", s.Asking, s.Status, s.Attention)
	}

	// The phone lists it with its options and answers with a number.
	phoneSrv := httptest.NewServer(srv.PhoneHandler(ui.PhoneHandler()))
	defer phoneSrv.Close()
	jar, _ := cookiejar.New(nil)
	phone := &http.Client{Jar: jar}
	pairing, _ := srv.NewPairing()
	phoneDo(t, phone, "POST", phoneSrv.URL+"/pair", map[string]string{"code": pairing}, nil)
	_, state := phoneDo(t, phone, "GET", phoneSrv.URL+"/api/state", nil, nil)
	item := state["needs"].([]any)[0].(map[string]any)
	if item["kind"] != "choice" || item["text"] != "Do you trust the files in this folder?" || len(item["options"].([]any)) != 2 {
		t.Fatalf("phone item %v", item)
	}
	if code, _ := phoneDo(t, phone, "POST", phoneSrv.URL+"/api/missions/"+string(forge.ID)+"/answer", map[string]string{"choice": "always"}, nil); code != 400 {
		t.Fatalf("this menu has no always option, got %d", code)
	}
	if code, out := phoneDo(t, phone, "POST", phoneSrv.URL+"/api/missions/"+string(forge.ID)+"/answer", map[string]string{"choice": "1"}, nil); code != 200 {
		t.Fatalf("answer: %d %v", code, out)
	}
	for i := 0; i < 60; i++ {
		srv.Reap(ctx)
		if s, _ = c.Get(ctx, string(forge.ID)); s.Asking == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if s.Asking != nil || s.Status == domain.StatusNeedsInput || s.Attention != "" {
		t.Fatalf("still asking after the answer: %+v %s", s.Asking, s.Status)
	}
	screen, _ := rt.Capture(ctx, s.Runtime)
	// Picked with Enter on the highlighted option, as Claude Code takes it.
	if !strings.Contains(screen, "chose enter") {
		t.Fatalf("the key did not reach the menu:\n%s", screen)
	}
	found := false
	for _, e := range s.Events {
		found = found || e.Text == "Answered “Do you trust the files in this folder?”: Yes, proceed"
	}
	if !found {
		t.Fatalf("answer not in the history: %+v", s.Events)
	}
}
