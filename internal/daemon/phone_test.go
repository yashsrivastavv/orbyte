package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/daemon"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/lifecycle"
	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/store"
	"github.com/yashsrivastavv/orbyte/internal/ui"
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
