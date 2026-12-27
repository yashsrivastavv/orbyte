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

func TestStoreAppID(t *testing.T) {
	if got := storeAppID(`C:\Program Files\WindowsApps\orbyte.Orbyte_1.1.4.0_x64__67xd7yktx726w\Orbyte.exe`); got != "orbyte.Orbyte_67xd7yktx726w!Orbyte" {
		t.Error(got)
	}
	if got := storeAppID(`C:\Users\a\AppData\Local\Programs\Orbyte\Orbyte.exe`); got != "" {
		t.Error(got)
	}
}
