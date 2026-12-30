package main

// Orbyte's own window: a plain Windows window that holds WebView2, the web
// view Windows comes with (the engine of Edge, without the browser). Spoken
// to directly through COM, so there is no DLL to ship. Where WebView2 is
// missing the board opens in Edge's app mode instead (openInBrowser).
//
// Everything here runs on the thread that runs the message loop.

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	ole32  = syscall.NewLazyDLL("ole32.dll")
	dwmapi = syscall.NewLazyDLL("dwmapi.dll")

	pCoInitialize    = ole32.NewProc("CoInitializeEx")
	pCoTaskMemFree   = ole32.NewProc("CoTaskMemFree")
	pDwmAttribute    = dwmapi.NewProc("DwmSetWindowAttribute")
	pGetClientRect   = user32.NewProc("GetClientRect")
	pSetWindowPos    = user32.NewProc("SetWindowPos")
	pGetPlacement    = user32.NewProc("GetWindowPlacement")
	pSetPlacement    = user32.NewProc("SetWindowPlacement")
	pGetDpiForSystem = user32.NewProc("GetDpiForSystem")
	pParametersInfo  = user32.NewProc("SystemParametersInfoW")
	pLoadCursor      = user32.NewProc("LoadCursorW")
	pMonitorFromRect = user32.NewProc("MonitorFromRect")
	pCreateBrush     = syscall.NewLazyDLL("gdi32.dll").NewProc("CreateSolidBrush")
)

const (
	boardClass = "OrbyteBoard"

	wmMove       = 0x0003
	wmSize       = 0x0005
	wmSetFocus   = 0x0007
	wmDpiChanged = 0x02E0
	wmBoard      = 0x8005 // show the board (and the agent in board.agent)
	wmReload     = 0x8006 // the daemon is back: load the page again
)

type rect struct{ L, T, R, B int32 }

type placement struct {
	Length, Flags, Show uint32
	Min, Max            point
	Normal              rect
}

// com is a COM object: a pointer to a table of its methods.
type com struct{ vt *[64]uintptr }

// call runs a method. The directive keeps what the arguments point at in
// place: a call can come back into Go, and Go moves its stacks.
//
//go:uintptrescapes
func (c *com) call(method int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(c.vt[method], append([]uintptr{uintptr(unsafe.Pointer(c))}, args...)...)
	if int32(r) < 0 {
		return syscall.Errno(uint32(r))
	}
	return nil
}

func (c *com) keep() *com { c.call(1); return c } //nolint:errcheck // AddRef

// text calls a method that returns a string.
func (c *com) text(method int) string {
	var p *uint16
	if c.call(method, uintptr(unsafe.Pointer(&p))) != nil || p == nil {
		return ""
	}
	defer pCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), n*2)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n))
}

// handler is a COM object of ours that WebView2 calls back. All of its
// callbacks have the same shape: an error code or the sender, and a result.
type handler struct {
	vt *[4]uintptr
	fn func(a, b uintptr)
}

var (
	handlers  = map[*handler]bool{} // keeps them from being collected
	handlerVT *[4]uintptr
)

func newHandler(fn func(a, b uintptr)) uintptr {
	if handlerVT == nil {
		one := syscall.NewCallback(func(uintptr) uintptr { return 1 }) // they live as long as the app
		handlerVT = &[4]uintptr{
			syscall.NewCallback(func(this, _ uintptr, out *uintptr) uintptr { *out = this; return 0 }),
			one, one,
			syscall.NewCallback(func(this *handler, a, b uintptr) uintptr { this.fn(a, b); return 0 }),
		}
	}
	h := &handler{vt: handlerVT, fn: fn}
	handlers[h] = true
	return uintptr(unsafe.Pointer(h))
}

// board is the window and what is in it.
type board struct {
	wnd        uintptr
	controller *com
	view       *com
	starting   bool
	agent      string // to open once the page is up
	loaded     bool   // the board itself is showing, not our "not answering" page
	ours       bool   // the next navigation is our own page
	onLoad     func(ok bool)
}

// webviewDLL is the installed WebView2's library, or "".
func webviewDLL() string {
	const key = `Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	for _, k := range []struct {
		root syscall.Handle
		path string
	}{
		{syscall.HKEY_LOCAL_MACHINE, `SOFTWARE\WOW6432Node\` + key},
		{syscall.HKEY_LOCAL_MACHINE, `SOFTWARE\` + key},
		{syscall.HKEY_CURRENT_USER, `Software\` + key},
	} {
		dir, v := regText(k.root, k.path, "location"), regText(k.root, k.path, "pv")
		if dir == "" || v == "" || v == "0.0.0.0" {
			continue
		}
		p := filepath.Join(dir, v, "EBWebView", "x64", "EmbeddedBrowserWebView.dll")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func regText(root syscall.Handle, path, name string) string {
	var k syscall.Handle
	if syscall.RegOpenKeyEx(root, u16(path), 0, syscall.KEY_READ, &k) != nil {
		return ""
	}
	defer syscall.RegCloseKey(k)
	buf := make([]uint16, 1024)
	n := uint32(len(buf)*2 - 2)
	if syscall.RegQueryValueEx(k, u16(name), nil, nil, (*byte)(unsafe.Pointer(&buf[0])), &n) != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func windowData() string { return filepath.Join(os.Getenv("LOCALAPPDATA"), "Orbyte") }

// showBoard brings the window up, making it first when there is none. An
// error means this PC cannot do it and the board belongs in a browser.
func (a *app) showBoard() error {
	b := &a.board
	if b.wnd == 0 {
		dll := webviewDLL()
		if dll == "" {
			return errors.New("WebView2 is not installed")
		}
		if err := a.createBoard(); err != nil {
			return err
		}
		if err := a.startWebview(dll); err != nil {
			pDestroyWindow.Call(b.wnd)
			return err
		}
	} else if b.view != nil && b.agent != "" && b.loaded {
		id, _ := json.Marshal(b.agent)
		b.agent = ""
		b.view.call(29, uintptr(unsafe.Pointer(u16("openFromTray("+string(id)+")"))), 0) //nolint:errcheck
	}
	if r, _, _ := pIsIconic.Call(b.wnd); r != 0 {
		pShowWindow.Call(b.wnd, 9) // SW_RESTORE
	} else if r, _, _ := pIsWindowVisible.Call(b.wnd); r == 0 {
		pShowWindow.Call(b.wnd, 5) // SW_SHOW
	}
	if b.controller != nil {
		b.controller.call(4, 1) //nolint:errcheck // visible
	}
	pSetForeground.Call(b.wnd)
	return nil
}

func (a *app) createBoard() error {
	inst, _, _ := pGetModuleHandle.Call(0)
	if a.boardReady == 0 {
		big, _, _ := pLoadImage.Call(inst, 1, 1, 0, 0, 0x40) // the default size for a window's big icon
		cursor, _, _ := pLoadCursor.Call(0, 32512)
		brush, _, _ := pCreateBrush.Call(0x00131212) // the board's dark background, until the page is drawn
		wc := wndClass{WndProc: syscall.NewCallback(boardProc), Instance: syscall.Handle(inst), ClassName: u16(boardClass),
			Icon: syscall.Handle(big), IconSm: a.icon, Cursor: syscall.Handle(cursor), Background: syscall.Handle(brush)}
		wc.Size = uint32(unsafe.Sizeof(wc))
		r, _, err := pRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))
		if r == 0 {
			return err
		}
		a.boardReady = r
	}
	dpi := uintptr(96)
	if pGetDpiForSystem.Find() == nil {
		dpi, _, _ = pGetDpiForSystem.Call()
	}
	var work rect
	pParametersInfo.Call(0x30, 0, uintptr(unsafe.Pointer(&work)), 0) // SPI_GETWORKAREA
	w := min(1440*int32(dpi)/96, (work.R-work.L)*95/100)
	h := min(900*int32(dpi)/96, (work.B-work.T)*95/100)
	x, y := work.L+(work.R-work.L-w)/2, work.T+(work.B-work.T-h)/2
	wnd, _, err := pCreateWindow.Call(0, uintptr(unsafe.Pointer(u16(boardClass))), uintptr(unsafe.Pointer(u16("Orbyte"))),
		0x00CF0000, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, inst, 0) // WS_OVERLAPPEDWINDOW
	if wnd == 0 {
		return err
	}
	a.board = board{wnd: wnd, agent: a.board.agent, onLoad: a.board.onLoad}
	a.dark(true)
	a.restorePlace()
	return nil
}

// dark colours the title bar with the page's theme.
func (a *app) dark(on bool) {
	v := int32(0)
	if on {
		v = 1
	}
	if pDwmAttribute.Find() == nil {
		pDwmAttribute.Call(a.board.wnd, 20, uintptr(unsafe.Pointer(&v)), 4)
	}
}

// startWebview puts WebView2 in the window. It answers later, through the
// handlers.
func (a *app) startWebview(dll string) error {
	b := &a.board
	pCoInitialize.Call(0, 2) // apartment threaded, as WebView2 needs
	create := syscall.NewLazyDLL(dll).NewProc("CreateWebViewEnvironmentWithOptionsInternal")
	if err := create.Find(); err != nil {
		return err
	}
	b.starting = true
	failed := func(why string) {
		// This PC has WebView2 but it does not start: use the browser.
		b.starting = false
		wnd := b.wnd
		agent := b.agent
		b.agent = ""
		a.noWebview.Store(true)
		pDestroyWindow.Call(wnd)
		go a.openInBrowser(agent)
	}
	ready := newHandler(func(code, result uintptr) {
		if int32(code) < 0 || result == 0 {
			failed("controller")
			return
		}
		b.starting = false
		b.controller = (*com)(ptr(result)).keep()
		var view *com
		if b.controller.call(25, uintptr(unsafe.Pointer(&view))) != nil || view == nil {
			failed("view")
			return
		}
		b.view = view
		a.setUpView()
	})
	env := newHandler(func(code, result uintptr) {
		if int32(code) < 0 || result == 0 || (*com)(ptr(result)).call(3, b.wnd, ready) != nil {
			failed("environment")
		}
	})
	r, _, _ := create.Call(1, 0, uintptr(unsafe.Pointer(u16(filepath.Join(windowData(), "webview")))), 0, env)
	if int32(r) < 0 {
		return syscall.Errno(uint32(r))
	}
	return nil
}

// ptr turns an address WebView2 gave us into a pointer. It is not Go memory,
// so the collector has no say in it.
func ptr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

// bridge gives the page the same way to talk to the app as on a Mac, and says
// that this window has a title bar of its own, so the page leaves no room for one
// (an older page, from an Orbyte in WSL not updated yet, is told afterwards).
const bridge = `window.orbyteTitleBar = true; window.webkit = { messageHandlers: { orbyte: { postMessage: (m) => window.chrome.webview.postMessage(m) } } };
addEventListener("DOMContentLoaded", () => document.documentElement.classList.remove("desktop", "glass"));`

func (a *app) setUpView() {
	b := &a.board
	var settings *com
	if b.view.call(3, uintptr(unsafe.Pointer(&settings))) == nil && settings != nil {
		settings.call(10, 0) //nolint:errcheck // no status bar with addresses in it
		settings.call(20, 0) //nolint:errcheck // our own error page
	}
	var token int64
	on := func(method int, fn func(sender, args uintptr)) {
		b.view.call(method, newHandler(fn), uintptr(unsafe.Pointer(&token))) //nolint:errcheck
	}
	on(7, func(_, args uintptr) { // about to load a page
		ev := (*com)(ptr(args))
		if b.ours {
			b.ours = false
			return
		}
		if to := ev.text(3); !isBoard(to) {
			ev.call(8, 1) //nolint:errcheck // cancel
			openLink(to)
		}
	})
	on(44, func(_, args uintptr) { // a link that opens a new window
		ev := (*com)(ptr(args))
		ev.call(6, 1) //nolint:errcheck // handled
		openLink(ev.text(3))
	})
	on(15, func(_, args uintptr) { // loaded, or not
		var ok int32
		(*com)(ptr(args)).call(3, uintptr(unsafe.Pointer(&ok))) //nolint:errcheck
		at := b.view.text(4)
		b.loaded = ok != 0 && isBoard(at)
		if ok == 0 && isBoard(at) {
			a.notAnswering()
		}
		if b.onLoad != nil {
			b.onLoad(b.loaded)
		}
	})
	on(34, func(_, args uintptr) { // the page has something to say
		ev := (*com)(ptr(args))
		if !isBoard(ev.text(3)) {
			return
		}
		var m struct {
			Theme   string
			Restart bool
		}
		if json.Unmarshal([]byte(ev.text(4)), &m) != nil {
			return
		}
		if m.Theme != "" {
			a.dark(m.Theme != "light")
		}
		if m.Restart {
			go a.reconnect()
		}
	})
	on(25, func(_, args uintptr) { // part of the web view crashed
		var kind int32
		(*com)(ptr(args)).call(3, uintptr(unsafe.Pointer(&kind))) //nolint:errcheck
		if kind == 0 {                                            // all of it: make the window again
			agent := b.agent
			pDestroyWindow.Call(b.wnd)
			b.agent = agent
			pPostMessage.Call(uintptr(a.wnd), wmBoard, 0, 0)
		} else if kind == 1 {
			b.view.call(31) //nolint:errcheck // the page only: load it again
		}
	})
	b.view.call(27, uintptr(unsafe.Pointer(u16(bridge))), 0) //nolint:errcheck
	a.fit()
	a.loadBoard()
	b.controller.call(12, 0) //nolint:errcheck // the keyboard goes to the page
}

func (a *app) loadBoard() {
	b := &a.board
	to := base + "/"
	if b.agent != "" {
		to += "#agent=" + url.PathEscape(b.agent)
		b.agent = ""
	}
	b.view.call(5, uintptr(unsafe.Pointer(u16(to)))) //nolint:errcheck
}

const waitingPage = `<!doctype html><meta charset="utf-8"><title>Orbyte</title><style>
body{margin:0;height:100vh;display:grid;place-items:center;background:#121213;color:#F1F0EC;font:15px/1.6 "Segoe UI Variable Text","Segoe UI",sans-serif;text-align:center}
h1{font-size:22px;font-weight:600;margin:0 0 8px}p{margin:0;color:#918F89;max-width:420px}</style>
<div><h1>Connecting to Orbyte…</h1><p>Orbyte is not answering yet. This page opens by itself as soon as it does. If it does not, choose Quit Orbyte from its icon next to the clock, then open Orbyte again.</p></div>`

// notAnswering shows our own page where a browser would show its error, and
// loads the board once the daemon is there.
func (a *app) notAnswering() {
	a.board.ours = true
	a.board.view.call(6, uintptr(unsafe.Pointer(u16(waitingPage)))) //nolint:errcheck
	go a.reconnect()
}

func (a *app) reconnect() {
	time.Sleep(time.Second)
	for i := 0; i < 1800; i++ {
		if a.healthy() {
			pPostMessage.Call(uintptr(a.wnd), wmReload, 0, 0)
			return
		}
		if i == 10 {
			a.connect(false) // once: it may have been shut down with WSL
		}
		time.Sleep(time.Second)
	}
}

// isBoard reports whether an address is Orbyte's own.
func isBoard(address string) bool { return address == base || strings.HasPrefix(address, base+"/") }

// openLink opens a link in your browser: web pages and mail, nothing else.
func openLink(address string) {
	u, err := url.Parse(address)
	if err != nil {
		return
	}
	switch u.Scheme {
	case "http", "https", "mailto":
		go shellOpen("open", u.String(), "") //nolint:errcheck
	}
}

// fit makes the web view fill the window.
func (a *app) fit() {
	if a.board.controller == nil {
		return
	}
	var r rect
	pGetClientRect.Call(a.board.wnd, uintptr(unsafe.Pointer(&r)))
	a.board.controller.call(6, uintptr(unsafe.Pointer(&r))) //nolint:errcheck
}

func placeFile() string { return filepath.Join(windowData(), "window.json") }

func (a *app) savePlace() {
	p := placement{}
	p.Length = uint32(unsafe.Sizeof(p))
	if r, _, _ := pGetPlacement.Call(a.board.wnd, uintptr(unsafe.Pointer(&p))); r == 0 {
		return
	}
	if raw, err := json.Marshal(p); err == nil && os.MkdirAll(windowData(), 0o700) == nil {
		_ = os.WriteFile(placeFile(), raw, 0o600)
	}
}

// restorePlace puts the window where it was, if a screen is still there.
func (a *app) restorePlace() {
	raw, err := os.ReadFile(placeFile())
	var p placement
	if err != nil || json.Unmarshal(raw, &p) != nil || p.Normal.R-p.Normal.L < 400 || p.Normal.B-p.Normal.T < 300 {
		return
	}
	if m, _, _ := pMonitorFromRect.Call(uintptr(unsafe.Pointer(&p.Normal)), 0); m == 0 {
		return
	}
	p.Length = uint32(unsafe.Sizeof(p))
	if p.Show != 3 { // maximized stays; hidden or minimized does not
		p.Show = 1
	}
	pSetPlacement.Call(a.board.wnd, uintptr(unsafe.Pointer(&p)))
}

func boardProc(w uintptr, msg uint32, wp, lp uintptr) uintptr {
	b := &a.board
	if w == b.wnd && w != 0 {
		switch msg {
		case wmSize:
			a.fit()
			return 0
		case wmMove:
			if b.controller != nil {
				b.controller.call(23) //nolint:errcheck // menus and pop-ups follow
			}
		case wmSetFocus:
			if b.controller != nil {
				b.controller.call(12, 0) //nolint:errcheck
			}
			return 0
		case wmDpiChanged:
			r := (*rect)(ptr(lp))
			pSetWindowPos.Call(w, 0, uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0x14)
			return 0
		case wmClose:
			// Closing leaves Orbyte next to the clock, ready to come back at once.
			a.savePlace()
			if b.controller != nil {
				b.controller.call(4, 0) //nolint:errcheck // not visible: the page rests
			}
			pShowWindow.Call(w, 0)
			return 0
		case wmDestroy:
			a.savePlace()
			if b.controller != nil {
				b.controller.call(24) //nolint:errcheck // Close
			}
			*b = board{onLoad: b.onLoad}
			return 0
		}
	}
	r, _, _ := pDefWindowProc.Call(w, uintptr(msg), wp, lp)
	return r
}
