package daemon

// The phone app: a second listener on an address of your private network (a
// Tailscale address, say), separate from the loopback API. It serves a small
// app for your phone and an API that can do only what that app needs: see
// what needs you, answer a permission prompt, message an agent, approve or
// revise a plan. Every request needs a device cookie, which a phone gets by
// pairing with a one-time code from Settings on the computer.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/chatlog"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/qr"
	"github.com/yashsrivastavv/orbyte/internal/session"
)

const (
	phoneCookie   = "orbyte_phone"
	pairingTTL    = 10 * time.Minute
	maxPairFails  = 5
	maxPhones     = 10
	phoneChatTail = 40
)

// PhoneDevice is a paired phone. Only a hash of its token is kept.
type PhoneDevice struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Hash     string    `json:"hash"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"lastSeen"`
}

type phoneAuth struct {
	mu      sync.Mutex
	loaded  bool
	devices []PhoneDevice
	code    string // the current pairing code, "" when none
	codeExp time.Time
	fails   int
}

// PhoneInfo is what the Settings page shows about the phone app.
type PhoneInfo struct {
	Addr      string        `json:"addr"`      // configured address, "" = off
	URL       string        `json:"url"`       // http://addr, when on
	Listening bool          `json:"listening"` // the listener is up
	Error     string        `json:"error,omitempty"`
	Devices   []PhoneDevice `json:"devices"`
	// Suggest lists addresses of this computer a phone can reach: Tailscale
	// first, then the local network.
	Suggest []PhoneAddr `json:"suggest"`
	// Shell names the variable when the shell sets the address.
	Shell string `json:"shell,omitempty"`
	// OS is the computer's system (linux, darwin): firewall advice differs.
	OS string `json:"os"`
}

// PhoneAddr is one address the phone app could listen on.
type PhoneAddr struct {
	Addr  string `json:"addr"`
	Label string `json:"label"`
}

// DefaultPhonePort is where the phone app listens unless you say otherwise.
const DefaultPhonePort = "7734"

// phoneAddrs finds this computer's Tailscale and private-network addresses.
func phoneAddrs() []PhoneAddr {
	var found []ifaceAddr
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				found = append(found, ifaceAddr{ifc.Name, ipn.IP})
			}
		}
	}
	return suggestAddrs(found)
}

var macIface = regexp.MustCompile(`^en[0-9]+$`)

type ifaceAddr struct {
	name string
	ip   net.IP
}

// virtualIface names interfaces a phone can never reach: containers and
// virtual machines (Docker, Podman, libvirt, VirtualBox, VMware, Kubernetes).
func virtualIface(name string) bool {
	for _, p := range []string{"docker", "br-", "veth", "virbr", "vboxnet", "vmnet", "lxcbr", "lxdbr", "podman", "cni", "flannel", "cali", "weave", "kube", "tap", "bridge", "anpi", "awdl", "llw", "ap1"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// suggestAddrs picks the addresses a phone could reach, Tailscale first,
// named after the kind of network they are on.
func suggestAddrs(found []ifaceAddr) []PhoneAddr {
	var ts, lan []PhoneAddr
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	for _, f := range found {
		ip := f.ip.To4()
		if ip == nil || virtualIface(f.name) {
			continue
		}
		hp := net.JoinHostPort(ip.String(), DefaultPhonePort)
		switch {
		case cgnat.Contains(ip):
			ts = append(ts, PhoneAddr{hp, "Tailscale (" + f.name + "): works anywhere, encrypted"})
		case ip.IsPrivate():
			kind := "Local network"
			switch {
			case strings.HasPrefix(f.name, "wl") || strings.HasPrefix(f.name, "wifi"):
				kind = "Wi-Fi"
			case macIface.MatchString(f.name): // a Mac's en0, en1...
				kind = "Wi-Fi / Ethernet"
			case strings.HasPrefix(f.name, "en") || strings.HasPrefix(f.name, "eth"):
				kind = "Ethernet" // Linux: enp3s0, eno1, eth0...
			}
			lan = append(lan, PhoneAddr{hp, kind + " (" + f.name + "): same network only"})
		}
	}
	return append(ts, lan...)
}

func (s *Server) phonePath() string { return filepath.Join(s.PhoneDir, "phones.json") }

func (s *Server) phoneLoad() {
	a := &s.phone
	if a.loaded || s.PhoneDir == "" {
		return
	}
	a.loaded = true
	raw, err := os.ReadFile(s.phonePath())
	if err == nil {
		_ = json.Unmarshal(raw, &a.devices)
	}
}

func (s *Server) phoneSave() error {
	raw, err := json.MarshalIndent(s.phone.devices, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.PhoneDir, 0o700); err != nil {
		return err
	}
	tmp := s.phonePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.phonePath())
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// pairAlphabet leaves out letters and digits people confuse (0/O, 1/I/L).
const pairAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func pairingCode() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	out := make([]byte, len(b))
	for i, c := range b {
		out[i] = pairAlphabet[int(c)%len(pairAlphabet)]
	}
	return string(out[:4]) + "-" + string(out[4:])
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// NewPairing makes a fresh one-time pairing code, valid for 10 minutes; it
// replaces any earlier one.
func (s *Server) NewPairing() (code string, expires time.Time) {
	a := &s.phone
	a.mu.Lock()
	defer a.mu.Unlock()
	a.code, a.codeExp, a.fails = pairingCode(), time.Now().Add(pairingTTL), 0
	return a.code, a.codeExp
}

// pair trades a pairing code for a device token.
func (s *Server) pair(code, name string) (string, error) {
	a := &s.phone
	a.mu.Lock()
	defer a.mu.Unlock()
	s.phoneLoad()
	code = strings.ToUpper(strings.TrimSpace(code))
	if a.code == "" || time.Now().After(a.codeExp) {
		a.code = ""
		return "", errors.New("This code has expired. Make a new one in Orbyte's Settings on your computer.")
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(a.code)) != 1 {
		a.fails++
		if a.fails >= maxPairFails {
			a.code = "" // too many guesses: the code is spent
			return "", errors.New("Too many wrong codes. Make a new one in Orbyte's Settings on your computer.")
		}
		return "", errors.New("That code is not right. Check it in Orbyte's Settings on your computer.")
	}
	a.code = ""
	if len(a.devices) >= maxPhones {
		return "", fmt.Errorf("%d phones are paired already: remove one in Settings first", maxPhones)
	}
	token := randomToken(32)
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Phone"
	}
	if len(name) > 60 {
		name = name[:60]
	}
	now := time.Now()
	a.devices = append(a.devices, PhoneDevice{ID: randomToken(6), Name: name, Hash: hashToken(token), Created: now, LastSeen: now})
	if err := s.phoneSave(); err != nil {
		a.devices = a.devices[:len(a.devices)-1]
		return "", err
	}
	return token, nil
}

// phoneDevice returns the device a request's cookie belongs to.
func (s *Server) phoneDevice(r *http.Request) (PhoneDevice, bool) {
	c, err := r.Cookie(phoneCookie)
	if err != nil || c.Value == "" {
		return PhoneDevice{}, false
	}
	h := hashToken(c.Value)
	a := &s.phone
	a.mu.Lock()
	defer a.mu.Unlock()
	s.phoneLoad()
	for i := range a.devices {
		if subtle.ConstantTimeCompare([]byte(a.devices[i].Hash), []byte(h)) == 1 {
			if time.Since(a.devices[i].LastSeen) > time.Hour {
				a.devices[i].LastSeen = time.Now()
				_ = s.phoneSave()
			}
			return a.devices[i], true
		}
	}
	return PhoneDevice{}, false
}

// PhoneDevices lists the paired phones (hashes left out).
func (s *Server) PhoneDevices() []PhoneDevice {
	a := &s.phone
	a.mu.Lock()
	defer a.mu.Unlock()
	s.phoneLoad()
	out := make([]PhoneDevice, 0, len(a.devices))
	for _, d := range a.devices {
		d.Hash = ""
		out = append(out, d)
	}
	return out
}

// RemovePhone unpairs a phone.
func (s *Server) RemovePhone(id string) error {
	a := &s.phone
	a.mu.Lock()
	defer a.mu.Unlock()
	s.phoneLoad()
	for i, d := range a.devices {
		if d.ID == id {
			a.devices = append(a.devices[:i], a.devices[i+1:]...)
			return s.phoneSave()
		}
	}
	return errors.New("no such phone")
}

// phoneRoutes are the computer-side controls (loopback API).
func (s *Server) phoneRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/phone", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.phoneInfo())
	})
	// Turn the phone app on (or move it) now, and remember the address.
	mux.HandleFunc("POST /api/v1/phone/enable", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Addr string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if err := s.setPhoneAddr(strings.TrimSpace(req.Addr)); err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 200, s.phoneInfo())
	})
	mux.HandleFunc("POST /api/v1/phone/disable", func(w http.ResponseWriter, r *http.Request) {
		if err := s.setPhoneAddr(""); err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 200, s.phoneInfo())
	})
	mux.HandleFunc("POST /api/v1/phone/pair", func(w http.ResponseWriter, r *http.Request) {
		info := s.phoneInfo()
		if !info.Listening {
			writeJSON(w, http.StatusConflict, errorBody{Error: "The phone app is off: turn it on in Settings › Phone first."})
			return
		}
		code, exp := s.NewPairing()
		link := info.URL + "/pair?code=" + url.QueryEscape(code)
		out := map[string]any{"code": code, "expires": exp, "url": link}
		// The same link as a QR code: the iPhone camera opens it in Safari,
		// and the Orbyte iOS app's scanner pairs with it directly.
		if c, err := qr.Encode(link); err == nil {
			out["qr"] = c.SVG(6, "#10131A", "#FFFFFF")
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("DELETE /api/v1/phone/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.RemovePhone(r.PathValue("id")); err != nil {
			writeJSON(w, http.StatusNotFound, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 200, s.phoneInfo())
	})
}

func (s *Server) phoneInfo() PhoneInfo {
	s.phoneMu.Lock()
	info := PhoneInfo{Addr: s.phoneAddr, Listening: s.phoneUp, Error: s.phoneErr, URL: s.PhoneURL, OS: runtime.GOOS}
	s.phoneMu.Unlock()
	if info.Addr != "" {
		if info.URL == "" {
			info.URL = "http://" + info.Addr
		}
	}
	info.Devices = s.PhoneDevices()
	info.Suggest = phoneAddrs()
	if s.Sessions.Settings != nil {
		if name, ok := s.Sessions.Settings.FromShell("remote.addr"); ok {
			info.Shell = name
		}
	}
	return info
}

// StartPhone runs the phone app on addr for as long as ctx lasts, or until
// the address changes; "" turns it off. static serves the app's files.
func (s *Server) StartPhone(ctx context.Context, addr string, static http.Handler) {
	s.phoneMu.Lock()
	s.phoneCtx, s.phoneStatic = ctx, static
	s.phoneMu.Unlock()
	s.runPhoneAt(addr)
}

func (s *Server) runPhoneAt(addr string) {
	s.phoneMu.Lock()
	stopOld := s.phoneStop
	s.phoneStop = nil
	s.phoneMu.Unlock()
	if stopOld != nil {
		stopOld() // waits for the old listener, which takes phoneMu as it ends
	}
	s.phoneMu.Lock()
	base, static := s.phoneCtx, s.phoneStatic
	s.phoneAddr, s.phoneErr = addr, ""
	s.phoneMu.Unlock()
	if addr == "" || base == nil || static == nil {
		return
	}
	ctx, stop := context.WithCancel(base)
	done := make(chan struct{})
	s.phoneMu.Lock()
	s.phoneStop = func() { stop(); <-done }
	s.phoneMu.Unlock()
	go func() {
		defer close(done)
		if err := s.RunPhone(ctx, addr, static); err != nil {
			s.Log.Warn("phone app not started", "addr", addr, "err", err)
		}
	}()
	// Let the listener come up (or fail) before anyone asks.
	for i := 0; i < 20; i++ {
		s.phoneMu.Lock()
		up, failed := s.phoneUp, s.phoneErr != ""
		s.phoneMu.Unlock()
		if up || failed {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// setPhoneAddr saves the phone app's address and moves the listener there.
func (s *Server) setPhoneAddr(addr string) error {
	st := s.Sessions.Settings
	if st == nil {
		return errors.New("settings are not available")
	}
	if name, ok := st.FromShell("remote.addr"); ok {
		return fmt.Errorf("the address is set in your shell by %s; change it there", name)
	}
	f := st.File()
	f.Remote.Addr = addr
	if err := st.Save(f); err != nil {
		return err
	}
	s.applyPhoneURL()
	s.runPhoneAt(addr)
	s.phoneMu.Lock()
	err := s.phoneErr
	s.phoneMu.Unlock()
	if err != "" {
		return errors.New("could not listen on " + addr + ": " + err)
	}
	return nil
}

// applyPhoneURL works out the address phones use from the settings.
func (s *Server) applyPhoneURL() {
	st := s.Sessions.Settings
	if st == nil {
		return
	}
	addr := st.Value("remote.addr", "")
	url := ""
	if addr != "" {
		url = strings.TrimRight(st.Value("remote.url", "http://"+addr), "/")
	}
	s.phoneMu.Lock()
	s.PhoneURL = url
	s.phoneMu.Unlock()
}

func (s *Server) phoneURL() string {
	s.phoneMu.Lock()
	defer s.phoneMu.Unlock()
	return s.PhoneURL
}

// ApplyPhoneSettings follows a settings change without a restart.
func (s *Server) ApplyPhoneSettings() {
	if s.Sessions.Settings == nil {
		return
	}
	s.applyPhoneURL()
	addr := s.Sessions.Settings.Value("remote.addr", "")
	s.phoneMu.Lock()
	same := addr == s.phoneAddr
	s.phoneMu.Unlock()
	if !same {
		s.runPhoneAt(addr)
	}
}

// RunPhone serves the phone app on addr until ctx ends. It never listens on
// every network at once: addr must name one address.
func (s *Server) RunPhone(ctx context.Context, addr string, static http.Handler) error {
	s.phoneMu.Lock()
	s.phoneAddr = addr
	s.phoneMu.Unlock()
	fail := func(err error) error {
		s.phoneMu.Lock()
		s.phoneErr = err.Error()
		s.phoneMu.Unlock()
		return err
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fail(fmt.Errorf("phone address %q must be host:port", addr))
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return fail(fmt.Errorf("phone address %q would listen on every network; use one address", addr))
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fail(err)
	}
	srv := &http.Server{Handler: s.PhoneHandler(static), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()
	s.phoneMu.Lock()
	s.phoneUp, s.phoneErr = true, ""
	s.phoneMu.Unlock()
	s.Log.Info("phone app listening", "url", "http://"+addr)
	err = srv.Serve(ln)
	s.phoneMu.Lock()
	s.phoneUp = false
	s.phoneMu.Unlock()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fail(err)
}

// PhoneHandler is the phone listener's whole surface.
func (s *Server) PhoneHandler(static http.Handler) http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/state", s.phoneState)
	api.HandleFunc("GET /api/missions/{id}", s.phoneMission)
	api.HandleFunc("POST /api/missions/{id}/answer", s.phoneAnswer)
	api.HandleFunc("POST /api/missions/{id}/send", s.phoneSend)
	api.HandleFunc("GET /api/plans/{key}", s.phonePlan)
	api.HandleFunc("GET /api/prs", s.phonePRs)
	api.HandleFunc("POST /api/missions/{id}/signoff", s.phoneSignOff)
	api.HandleFunc("POST /api/notify/test", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.Notifier.Test(r.Context(), s.testNote("your phone")))
	})
	api.HandleFunc("POST /api/plans/{key}/approve", s.phonePlanAct)
	api.HandleFunc("POST /api/plans/{key}/revise", s.phonePlanAct)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; form-action 'self'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			// Same-origin only: a page elsewhere cannot make the phone act.
			if o := r.Header.Get("Origin"); o != "" && !s.phoneOrigin(o, r.Host) {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		switch {
		case r.URL.Path == "/pair":
			s.phonePair(w, r)
			return
		case strings.HasPrefix(r.URL.Path, "/api/"):
			if _, ok := s.phoneDevice(r); !ok {
				writeJSON(w, http.StatusUnauthorized, errorBody{Error: "This phone is not paired. Pair it from Orbyte's Settings on your computer."})
				return
			}
			if r.Method == http.MethodPost && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				writeJSON(w, http.StatusUnsupportedMediaType, errorBody{Error: "send JSON"})
				return
			}
			api.ServeHTTP(w, r)
			return
		}
		// The app's files; unknown paths are the app itself (it routes /m/<id>
		// and /p/<key> in the browser).
		if !strings.Contains(r.URL.Path[1:], ".") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			static.ServeHTTP(w, r2)
			return
		}
		static.ServeHTTP(w, r)
	})
}

// phoneOrigin accepts the phone app's own origin: the address it was asked
// on, or the public URL in front of it (Tailscale Serve may pass the backend
// address as Host).
func (s *Server) phoneOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Host == host {
		return true
	}
	if base := s.phoneURL(); base != "" {
		if p, err := url.Parse(base); err == nil && p.Host == u.Host && p.Scheme == u.Scheme {
			return true
		}
	}
	return false
}

// phonePair: GET shows the code form (never pairs, so link previews cannot
// spend the code); POST pairs and sets the device cookie.
func (s *Server) phonePair(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		http.Redirect(w, r, "/#pair="+url.QueryEscape(r.URL.Query().Get("code")), http.StatusFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Code, Name string
		Client     string // "ios" or "android": the Orbyte app, which keeps the token itself
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, 400, errorBody{Error: "send the code"})
		return
	}
	token, err := s.pair(req.Code, req.Name)
	if err != nil {
		writeJSON(w, http.StatusForbidden, errorBody{Error: err.Error()})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: phoneCookie, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600, Secure: r.TLS != nil})
	s.Log.Info("phone paired", "name", req.Name, "client", req.Client)
	out := map[string]string{"status": "paired"}
	if req.Client == "ios" || req.Client == "android" {
		// The app stores it in the Keychain and hands it to its web view as
		// this same cookie; nothing else learns it.
		host, _ := os.Hostname()
		out["token"], out["cookie"], out["host"] = token, phoneCookie, host
	}
	writeJSON(w, 200, out)
}

// PhoneItem is one thing waiting on you, or one agent, as the phone shows it.
type PhoneItem struct {
	Kind    string     `json:"kind"` // permission | question | choice | plan | merge
	ID      string     `json:"id,omitempty"`
	Name    string     `json:"name,omitempty"`
	Role    string     `json:"role,omitempty"`
	Mission string     `json:"mission,omitempty"`
	Text    string     `json:"text"`
	At      time.Time  `json:"at"`
	PR      *phonePR   `json:"pr,omitempty"`
	Plan    *phonePlan `json:"plan,omitempty"`
	// Options: for a choice, Claude Code's menu; answer with "1", "2"...
	Options []string `json:"options,omitempty"`
	// SignOff: for a signoff, the finished Dev's changes.
	SignOff *domain.SignOff `json:"signOff,omitempty"`
	// Plan: for a signoff, the plan that carries on once you approve.
	InPlan string `json:"inPlan,omitempty"`
	// Checks: for a signoff, what approving sends it to by default.
	Checks []string `json:"checks,omitempty"`
}

type phonePR struct {
	Number   int    `json:"number"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Provider string `json:"provider"`
	CI       string `json:"ci"`
}

type phonePlan struct {
	Key     string            `json:"key"`
	Summary string            `json:"summary"`
	Status  string            `json:"status"`
	Repo    string            `json:"repo"`
	Tasks   []domain.PlanTask `json:"tasks"`
}

// PhoneAgent is one crew member in the phone's list.
type PhoneAgent struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Role    string   `json:"role"`
	Mission string   `json:"mission,omitempty"`
	Repo    string   `json:"repo,omitempty"` // the project: the repository's folder name
	Status  string   `json:"status"`
	Needs   bool     `json:"needs"`
	PR      *phonePR `json:"pr,omitempty"`
}

func toPhonePR(p *domain.PullRequest) *phonePR {
	if p == nil {
		return nil
	}
	return &phonePR{Number: p.Number, Title: p.Title, URL: p.URL, Provider: p.Provider, CI: string(p.CI)}
}

func toPhonePlan(p domain.Plan) *phonePlan {
	return &phonePlan{Key: p.Key, Summary: p.Summary, Status: string(p.Status), Repo: filepath.Base(p.RepoPath), Tasks: p.Tasks}
}

func (s *Server) phoneState(w http.ResponseWriter, r *http.Request) {
	all, err := s.Sessions.Store.List(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	plans, _ := s.Sessions.Store.ListPlans(r.Context())
	needs := []PhoneItem{}
	crew := []PhoneAgent{}
	for _, p := range plans {
		if p.Status == domain.PlanProposed {
			at := p.UpdatedAt
			if p.ProposedAt != nil {
				at = *p.ProposedAt
			}
			needs = append(needs, PhoneItem{Kind: "plan", Mission: p.Key, Text: p.Summary, At: at, Plan: toPhonePlan(p)})
		}
	}
	for _, x := range all {
		if x.Archived || x.Terminated {
			continue
		}
		st := x.Status()
		a := PhoneAgent{ID: string(x.ID), Name: x.Name, Role: string(x.Role), Mission: x.Mission, Repo: repoName(x.RepoPath), Status: string(st), PR: toPhonePR(x.PR)}
		switch {
		case st == domain.StatusNeedsInput:
			a.Needs = true
			text := x.Attention
			if text == "" {
				text = "Waiting for your input"
			}
			kind := "question"
			var options []string
			switch {
			case x.Asking != nil:
				// A Claude Code menu before the agent runs: answer with a digit.
				kind, options, text = "choice", x.Asking.Options, x.Asking.Question
			case x.Menu != nil && !session.IsYesNo(x.Menu):
				// Claude's own question: its options, without the one that
				// takes typed words and what comes after it.
				kind, options, text = "choice", x.Menu.Options, x.Menu.Question
				if w := x.Menu.Write; w > 0 {
					options = options[:w-1]
				}
			case x.Activity == domain.ActivityBlocked || strings.Contains(strings.ToLower(text), "wants to use"):
				kind = "permission"
			}
			needs = append(needs, PhoneItem{Kind: kind, ID: string(x.ID), Name: x.Name, Role: string(x.Role), Mission: x.Mission, Text: text, At: x.ActivityAt, Options: options})
		case st == domain.StatusSignOff && x.SignOff != nil:
			a.Needs = true
			needs = append(needs, PhoneItem{Kind: "signoff", ID: string(x.ID), Name: x.Name, Role: string(x.Role), Mission: x.Mission,
				Text: domain.TaskTitle(x.Prompt), At: x.SignOff.At, PR: toPhonePR(x.PR), SignOff: x.SignOff,
				InPlan: s.planOf(r.Context(), x.ID), Checks: s.defaultChecks(x)})
		case st == domain.StatusPRReady && x.PR != nil:
			a.Needs = true
			needs = append(needs, PhoneItem{Kind: "merge", ID: string(x.ID), Name: x.Name, Role: string(x.Role), Mission: x.Mission, Text: x.PR.Title, At: x.ActivityAt, PR: toPhonePR(x.PR)})
		}
		crew = append(crew, a)
	}
	sort.SliceStable(needs, func(i, j int) bool { return needs[i].At.Before(needs[j].At) })
	host, _ := os.Hostname()
	writeJSON(w, 200, map[string]any{"needs": needs, "crew": crew, "host": host})
}

func (s *Server) phoneSession(w http.ResponseWriter, r *http.Request) (domain.Session, bool) {
	x, err := s.Sessions.Store.Get(r.Context(), domain.SessionID(r.PathValue("id")))
	if err != nil {
		writeJSON(w, http.StatusNotFound, errorBody{Error: "no such agent"})
		return domain.Session{}, false
	}
	return x, true
}

func (s *Server) phoneMission(w http.ResponseWriter, r *http.Request) {
	x, ok := s.phoneSession(w, r)
	if !ok {
		return
	}
	out := map[string]any{"agent": PhoneAgent{ID: string(x.ID), Name: x.Name, Role: string(x.Role), Mission: x.Mission, Repo: repoName(x.RepoPath),
		Status: string(x.Status()), Needs: x.Status() == domain.StatusNeedsInput || x.Status() == domain.StatusPRReady, PR: toPhonePR(x.PR)},
		"title": domain.TaskTitle(x.Prompt), "attention": x.Attention, "activity": string(x.Activity), "chat": []chatlog.Item{}}
	if x.Asking != nil {
		out["asking"] = x.Asking
	}
	if x.SignOff != nil {
		out["signOff"], out["inPlan"], out["checks"] = x.SignOff, s.planOf(r.Context(), x.ID), s.defaultChecks(x)
	}
	if path := s.transcriptFor(x); path != "" {
		l := s.chats.get(x.ID)
		if l.Update(path) == nil {
			items, _, _ := l.Snapshot(phoneChatTail)
			senders(items, x)
			out["chat"] = items
			// Where the tail starts in the whole conversation: the phone
			// numbers rows from it, so a row keeps its identity as new items
			// push the window along (rows numbered by place in the window
			// all changed at once, and the list could draw blank).
			out["chatStart"] = max(0, l.Len()-len(items))
		}
	}
	writeJSON(w, 200, out)
}

// phoneAnswer answers a permission menu: allow once, allow always, or deny.
func (s *Server) phoneAnswer(w http.ResponseWriter, r *http.Request) {
	x, ok := s.phoneSession(w, r)
	if !ok {
		return
	}
	var req struct{ Choice string }
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	switch c := req.Choice; {
	case c == "allow" || c == "always" || c == "deny":
	case len(c) == 1 && c[0] >= '1' && c[0] <= '9':
	default:
		writeJSON(w, 400, errorBody{Error: "choice is allow, always, deny or an option's number"})
		return
	}
	if _, err := s.Sessions.Answer(r.Context(), string(x.ID), req.Choice); err != nil {
		if errors.Is(err, session.ErrNoMenu) {
			writeJSON(w, http.StatusConflict, errorBody{Error: x.Name + " is not waiting on you any more"})
			return
		}
		writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "sent"})
}

func (s *Server) phoneSend(w http.ResponseWriter, r *http.Request) {
	x, ok := s.phoneSession(w, r)
	if !ok {
		return
	}
	var req struct{ Text string }
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" || len(text) > 8000 {
		writeJSON(w, 400, errorBody{Error: "write a message (up to 8000 characters)"})
		return
	}
	msg, sent := s.withCrewUpdates(r.Context(), x, "You", text)
	if _, err := s.Sessions.SendLogged(r.Context(), string(x.ID), "You", msg, text); err != nil {
		writeErr(w, err)
		return
	}
	sent()
	writeJSON(w, 200, map[string]string{"status": "sent"})
}

func (s *Server) phonePlan(w http.ResponseWriter, r *http.Request) {
	p, err := s.Sessions.Store.GetPlan(r.Context(), strings.ToUpper(r.PathValue("key")))
	if err != nil {
		writeJSON(w, http.StatusNotFound, errorBody{Error: "no such plan"})
		return
	}
	writeJSON(w, 200, toPhonePlan(p))
}

func (s *Server) phonePlanAct(w http.ResponseWriter, r *http.Request) {
	if s.Plans == nil {
		writeJSON(w, http.StatusNotFound, errorBody{Error: "planning is off"})
		return
	}
	key := strings.ToUpper(r.PathValue("key"))
	var (
		p   domain.Plan
		err error
	)
	if strings.HasSuffix(r.URL.Path, "/approve") {
		p, err = s.Plans.Approve(r.Context(), key)
	} else {
		var req struct{ Feedback string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if strings.TrimSpace(req.Feedback) == "" {
			writeJSON(w, 400, errorBody{Error: "say what Core should change"})
			return
		}
		p, err = s.Plans.Revise(r.Context(), key, req.Feedback)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, toPhonePlan(p))
}

func repoName(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}

// PhonePR is one pull or merge request an agent opened, for the phone's PR tab.
type PhonePR struct {
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	URL      string    `json:"url"`
	Provider string    `json:"provider"` // github | gitlab
	State    string    `json:"state"`    // open | merged | closed
	CI       string    `json:"ci"`       // none | pending | passing | failing
	Draft    bool      `json:"draft,omitempty"`
	Conflict bool      `json:"conflict,omitempty"`
	Repo     string    `json:"repo"`
	Branch   string    `json:"branch,omitempty"`
	Mission  string    `json:"mission,omitempty"`
	Agent    string    `json:"agent"` // the session that owns it
	AgentID  string    `json:"agentId"`
	Role     string    `json:"role"`
	Live     bool      `json:"live"` // the agent is still on the crew (not archived or stopped for good)
	At       time.Time `json:"at"`
}

// phonePRs lists every PR/MR agents opened, archived agents' too, newest
// first. One PR owned by several sessions (a dev and its reviewer) is listed
// once, under the agent that opened it.
func (s *Server) phonePRs(w http.ResponseWriter, r *http.Request) {
	all, err := s.Sessions.Store.List(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	byURL := map[string]PhonePR{}
	for _, x := range all {
		if x.PR == nil || x.PR.URL == "" {
			continue
		}
		at := x.PR.ObservedAt
		if at.IsZero() {
			at = x.UpdatedAt
		}
		p := PhonePR{Number: x.PR.Number, Title: x.PR.Title, URL: x.PR.URL, Provider: x.PR.Provider,
			State: string(x.PR.State), CI: string(x.PR.CI), Draft: x.PR.Draft, Conflict: x.PR.Conflict,
			Repo: repoName(x.RepoPath), Branch: x.Branch, Mission: x.Mission, Agent: x.Name, AgentID: string(x.ID),
			Role: string(x.Role), Live: !x.Archived && !x.Terminated, At: at}
		old, seen := byURL[p.URL]
		switch {
		case !seen:
			byURL[p.URL] = p
		case old.Role != string(domain.RoleDev) && p.Role == string(domain.RoleDev):
			// The dev opened it; keep the freshest facts either way.
			if old.At.After(p.At) {
				p.State, p.CI, p.Draft, p.Conflict, p.At = old.State, old.CI, old.Draft, old.Conflict, old.At
			}
			byURL[p.URL] = p
		case p.At.After(old.At):
			old.State, old.CI, old.Draft, old.Conflict, old.At = p.State, p.CI, p.Draft, p.Conflict, p.At
			byURL[p.URL] = old
		}
	}
	out := make([]PhonePR, 0, len(byURL))
	for _, p := range byURL {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.After(out[j].At)
		}
		return out[i].URL < out[j].URL
	})
	writeJSON(w, 200, map[string]any{"prs": out})
}

// phoneSignOff approves a finished Dev's changes or asks for changes.
func (s *Server) phoneSignOff(w http.ResponseWriter, r *http.Request) {
	x, ok := s.phoneSession(w, r)
	if !ok {
		return
	}
	var req SignOffRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.answerSignOff(r.Context(), string(x.ID), req)
	if errors.Is(err, errNoSignOff) {
		writeJSON(w, http.StatusConflict, errorBody{Error: x.Name + " is not waiting for your sign-off any more"})
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"status": "sent", "started": res.Started, "plan": res.Plan, "messages": res.Messages})
}
