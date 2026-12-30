package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

// The structs must be laid out as Windows expects them.
func TestLayout(t *testing.T) {
	if n := unsafe.Sizeof(notifyIcon{}); n != 976 {
		t.Errorf("NOTIFYICONDATAW is %d bytes, want 976", n)
	}
	if n := unsafe.Sizeof(wndClass{}); n != 80 {
		t.Errorf("WNDCLASSEXW is %d bytes, want 80", n)
	}
}

func TestTrayIcon(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := a.createWindow(); err != nil {
		t.Fatal(err)
	}
	if !a.notify(nimAdd, nil) {
		if os.Getenv("CI") != "" {
			t.Skip("no taskbar in this session")
		}
		t.Fatal("the icon was not added")
	}
	if !a.notify(nimModify, &trayItem{ID: "x", Name: "Forge", Text: "Which branch?"}) {
		t.Error("the icon was not updated")
	}
	if !a.notify(nimDelete, nil) {
		t.Error("the icon was not removed")
	}
	pDestroyWindow.Call(uintptr(a.wnd))
}

var pPeekMessage = user32.NewProc("PeekMessageW")

func TestStartWithWindows(t *testing.T) {
	was := startsWithWindows()
	if was {
		t.Skip("Orbyte is installed here")
	}
	if err := setStartsWithWindows(true, `C:\x\Orbyte.exe`); err != nil || !startsWithWindows() {
		t.Fatal(err, startsWithWindows())
	}
	if err := setStartsWithWindows(false, ""); err != nil || startsWithWindows() {
		t.Fatal(err, startsWithWindows())
	}
}

func TestFresh(t *testing.T) {
	b := &app{seen: map[string]string{}}
	one := trayState{Needs: []trayItem{{ID: "1", Name: "Forge", Text: "Which branch?"}}}
	if b.fresh(one, true) != nil {
		t.Error("the first look must be quiet")
	}
	two := trayState{Needs: append(one.Needs, trayItem{ID: "2", Name: "Anvil", Text: "ready to merge"})}
	if n := b.fresh(two, true); n == nil || n.ID != "2" {
		t.Errorf("%+v", n)
	}
	if b.fresh(two, true) != nil {
		t.Error("said twice")
	}
	b.fresh(trayState{}, true)
	two.Focused = true
	if b.fresh(two, true) != nil {
		t.Error("must stay quiet while Orbyte is in front")
	}
}

func TestLine(t *testing.T) {
	b := &app{up: true, state: trayState{Running: 1, Working: 1}}
	if got := b.line(); got != "1 agent · 1 working" {
		t.Error(got)
	}
	b.state.Running, b.state.Needs = 3, []trayItem{{ID: "1"}}
	if got := b.line(); got != "3 agents · 1 working · 1 needs you" {
		t.Error(got)
	}
}

// Edge's app window is found by its class and title.
func TestBoardWindow(t *testing.T) {
	b := findBrowser()
	if b == "" {
		t.Skip("no Edge or Chrome")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<title>Orbyte</title>hello"))
	}))
	defer srv.Close()
	cmd := edge(b, srv.URL+"/", t.TempDir())
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	for i := 0; i < 60; i++ {
		if w := boardWindow(); w != 0 {
			pPostMessage.Call(w, wmClose, 0, 0)
			time.Sleep(2 * time.Second)
			if boardWindow() != 0 {
				t.Error("the window did not close")
			}
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatal("Edge's window was not found")
}

// Orbyte's own window loads the board, keeps other pages out, and says so
// itself when the daemon is away.
func TestOwnWindow(t *testing.T) {
	if webviewDLL() == "" {
		t.Skip("no WebView2")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Not t.TempDir: WebView2's own processes hold their files for a moment
	// after the window has closed, and failing to delete them is no failure.
	dir, err := os.MkdirTemp("", "orbyte-window")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 20 {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	})
	t.Setenv("LOCALAPPDATA", dir)
	asked := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/said" {
			asked <- r.URL.RawQuery
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<title>Orbyte</title><script>
			const app = window.webkit && window.webkit.messageHandlers.orbyte;
			app.postMessage({ theme: "light" });
			fetch("/said?" + (app ? "bridge" : "none") + location.hash.replace("#", "+"));</script>`))
	}))
	old := base
	base = srv.URL
	defer func() { base = old }()
	var loads []bool
	a.board = board{agent: "m-1", onLoad: func(ok bool) { loads = append(loads, ok) }}
	if err := a.showBoard(); err != nil {
		t.Fatal(err)
	}
	pump := func(what string, done func() bool) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); !done(); {
			var m message
			for {
				r, _, _ := pPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1)
				if r == 0 {
					break
				}
				pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
				pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
			}
			if time.Now().After(end) {
				t.Fatalf("timed out: %s (loads %v)", what, loads)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	pump("the board", func() bool { return len(loads) > 0 })
	if !loads[0] || a.noWebview.Load() {
		t.Fatalf("the board did not load: %v %v", loads, a.noWebview.Load())
	}
	if got := <-asked; got != "bridge+agent=m-1" {
		t.Errorf("the page saw %q", got)
	}
	if got := a.board.view.text(48); got != "Orbyte" {
		t.Errorf("title %q", got)
	}
	// Closing hides it, and it comes back.
	pump("closed", func() bool {
		pPostMessage.Call(a.board.wnd, wmClose, 0, 0)
		r, _, _ := pIsWindowVisible.Call(a.board.wnd)
		return r == 0
	})
	if err := a.showBoard(); err != nil {
		t.Error(err)
	}
	if r, _, _ := pIsWindowVisible.Call(a.board.wnd); r == 0 {
		t.Error("it did not come back")
	}
	// The daemon goes away.
	srv.CloseClientConnections()
	srv.Close()
	n := len(loads)
	a.loadBoard()
	pump("our own page", func() bool { return len(loads) >= n+2 })
	if a.board.loaded || isBoard(a.board.view.text(4)) {
		t.Errorf("still at %q", a.board.view.text(4))
	}
	pDestroyWindow.Call(a.board.wnd)
	if a.board.wnd != 0 {
		t.Error("the window is still known")
	}
}

func TestLinks(t *testing.T) {
	for u, want := range map[string]bool{base + "/": true, base: true, base + "/#agent=m-1": true, base + "0/": false, "https://github.com/": false, "file:///c:/": false} {
		if isBoard(u) != want {
			t.Errorf("isBoard(%q) = %v", u, !want)
		}
	}
}

func TestStoreAppID(t *testing.T) {
	if got := storeAppID(`C:\Program Files\WindowsApps\orbyte.Orbyte_1.1.4.0_x64__67xd7yktx726w\Orbyte.exe`); got != "orbyte.Orbyte_67xd7yktx726w!Orbyte" {
		t.Error(got)
	}
	if got := storeAppID(`C:\Users\a\AppData\Local\Programs\Orbyte\Orbyte.exe`); got != "" {
		t.Error(got)
	}
}
