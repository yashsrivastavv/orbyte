// Orbyte for Windows: an icon in the notification area that runs the Orbyte
// daemon, in WSL or (beta) on Windows itself, and shows the board in a window
// of its own (webview_windows.go).
//
// Closing the window leaves the agents working and the icon in place. For WSL
// the app also holds one hidden wsl.exe open: without it Windows shuts WSL down, and
// the agents with it, soon after the last Linux window closes.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/yashsrivastavv/orbyte/internal/update"
	"github.com/yashsrivastavv/orbyte/internal/wsl"
)

// Version is set when a release is built.
var Version = "dev"

const (
	downloadURL = "https://github.com/yashsrivastavv/orbyte/releases/latest"
	guideURL    = "https://learn.microsoft.com/windows/wsl/install"
	noWindow    = 0x08000000 // CREATE_NO_WINDOW
	newConsole  = 0x00000010 // CREATE_NEW_CONSOLE
)

// base is where the daemon answers. The tests change it.
var base = "http://127.0.0.1:7733"

type trayItem struct{ ID, Name, Text string }

type trayState struct {
	Version          string
	Running, Working int
	Needs            []trayItem
	Focused          bool
}

type app struct {
	wnd             syscall.Handle
	icon, iconNeeds syscall.Handle
	exe             string
	httpc           *http.Client
	mu              sync.Mutex
	state           trayState
	up              bool
	starting        string // what is being done, "" when nothing
	mode            string // modeWSL or modeNative
	distro          string
	hold            *exec.Cmd // the hidden wsl.exe that keeps WSL running
	seen            map[string]string
	balloon         string // the agent the last notification was about
	primed          bool   // the first look is done
	quitting        bool   // you chose Quit
	nudged          bool   // an older daemon was asked to restart
	board           board  // Orbyte's window; only the message loop's thread touches it
	boardReady      uintptr
	noWebview       atomic.Bool // WebView2 does not work here: use a browser
	want            string      // the agent the window was asked to open
}

var a = &app{httpc: &http.Client{Timeout: 3 * time.Second}, seen: map[string]string{}}

func main() {
	runtime.LockOSThread()
	background := false
	for _, s := range os.Args[1:] {
		background = background || s == "--background"
	}
	a.exe, _ = os.Executable()
	if a.packaged() && startsWithWindows() && justSignedIn() {
		background = true
	}
	if len(os.Args) == 2 && os.Args[1] == "--uninstall" {
		a.uninstall()
		return
	}
	background = background && !windowWasOpen()
	if _, _, err := pCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(u16("OrbyteDesktop")))); err == errAlreadyExists {
		showRunning(background)
		return
	}
	if err := a.createWindow(); err != nil {
		msgBox("Orbyte could not start: "+err.Error(), mbOK|mbError)
		os.Exit(1)
	}
	a.notify(nimAdd, nil)
	go func() {
		if a.connect(!background) && !background {
			a.openBoard("")
		}
		a.watch()
	}()
	var m message
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// An update replaces this program while its window may be open: the new one
// then opens the window again, instead of starting as its icon only.
func reopenFile() string { return filepath.Join(windowData(), "reopen") }

func (a *app) noteOpenWindow() {
	if a.board.wnd == 0 || a.quitting {
		return
	}
	if r, _, _ := pIsWindowVisible.Call(a.board.wnd); r != 0 {
		_ = os.WriteFile(reopenFile(), nil, 0o600)
	}
}

func windowWasOpen() bool {
	fi, err := os.Stat(reopenFile())
	_ = os.Remove(reopenFile())
	return err == nil && time.Since(fi.ModTime()) < 2*time.Minute
}

// showRunning asks the Orbyte that already runs to show its window.
func showRunning(background bool) {
	w, _, _ := pFindWindow.Call(uintptr(unsafe.Pointer(u16(windowClass))), 0)
	if w == 0 || background {
		return
	}
	var pid uint32
	pWindowThreadPID.Call(w, uintptr(unsafe.Pointer(&pid)))
	pAllowForeground.Call(uintptr(pid))
	pPostMessage.Call(w, wmShow, 0, 0)
}

func (a *app) createWindow() error {
	inst, _, _ := pGetModuleHandle.Call(0)
	a.icon, a.iconNeeds = loadIcon(inst, 1), loadIcon(inst, 2)
	r, _, _ := pRegisterMessage.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))
	wmTaskbarCreated = uint32(r)
	wc := wndClass{WndProc: syscall.NewCallback(wndProc), Instance: syscall.Handle(inst), ClassName: u16(windowClass), Icon: a.icon}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := pRegisterClass.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return err
	}
	w, _, err := pCreateWindow.Call(0, uintptr(unsafe.Pointer(u16(windowClass))), uintptr(unsafe.Pointer(u16("Orbyte tray"))), 0, 0, 0, 0, 0, 0, 0, inst, 0)
	if w == 0 {
		return err
	}
	a.wnd = syscall.Handle(w)
	return nil
}

func loadIcon(inst uintptr, id uintptr) syscall.Handle {
	w, _, _ := pMetrics.Call(49) // SM_CXSMICON
	h, _, _ := pMetrics.Call(50)
	r, _, _ := pLoadImage.Call(inst, id, 1, w, h, 0)
	return syscall.Handle(r)
}

func wndProc(w syscall.Handle, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case wmTray:
		switch uint32(lp) {
		case wmLButtonUp:
			go a.show("")
		case wmRButtonUp:
			a.menu()
		case balloonClick:
			a.mu.Lock()
			id := a.balloon
			a.mu.Unlock()
			go a.show(id)
		}
		return 0
	case wmShow:
		go a.show("")
		return 0
	case wmBoard:
		a.mu.Lock()
		if a.want != "" {
			a.board.agent, a.want = a.want, ""
		}
		a.mu.Unlock()
		if a.showBoard() != nil {
			agent := a.board.agent
			a.board.agent = ""
			a.noWebview.Store(true)
			go a.openInBrowser(agent)
		}
		return 0
	case wmReload:
		if a.board.view != nil {
			a.loadBoard()
		}
		return 0
	case wmRedraw:
		a.notify(nimModify, nil)
		return 0
	case wmQuit, wmClose:
		pDestroyWindow.Call(uintptr(w))
		return 0
	case wmDestroy:
		a.noteOpenWindow()
		if a.board.wnd != 0 {
			pDestroyWindow.Call(a.board.wnd)
		}
		a.notify(nimDelete, nil)
		a.release()
		pPostQuit.Call(0)
		return 0
	}
	if msg == wmTaskbarCreated && msg != 0 {
		a.notify(nimAdd, nil)
		return 0
	}
	r, _, _ := pDefWindowProc.Call(uintptr(w), uintptr(msg), wp, lp)
	return r
}

// notify adds, updates or removes the icon; with item it also shows a
// notification about that agent.
func (a *app) notify(op uintptr, item *trayItem) bool {
	a.mu.Lock()
	n := notifyIcon{Wnd: a.wnd, ID: 1, Flags: nifMessage | nifIcon | nifTip, Call: wmTray, Icon: a.icon}
	if len(a.state.Needs) > 0 && a.up {
		n.Icon = a.iconNeeds
	}
	put(n.Tip[:], "Orbyte: "+a.line())
	if item != nil {
		n.Flags |= nifInfo
		n.InfoFlags = niifUserLargeIcon
		put(n.InfoTitle[:], item.Name+" needs you")
		put(n.Info[:], item.Text)
		a.balloon = item.ID
	}
	a.mu.Unlock()
	n.Size = uint32(unsafe.Sizeof(n))
	r, _, _ := pNotifyIcon.Call(op, uintptr(unsafe.Pointer(&n)))
	return r != 0
}

func (a *app) redraw() { pPostMessage.Call(uintptr(a.wnd), wmRedraw, 0, 0) }

// line is what the crew is doing, in one line. The caller holds mu.
func (a *app) line() string {
	switch s := a.state; {
	case a.starting != "":
		return a.starting
	case !a.up:
		return "not running"
	case s.Running == 0:
		return "no agents running"
	default:
		l := fmt.Sprintf("%d agents · %d working", s.Running, s.Working)
		if s.Running == 1 {
			l = strings.Replace(l, "agents", "agent", 1)
		}
		if n := len(s.Needs); n > 0 {
			l += " · 1 needs you"
			if n > 1 {
				l = strings.TrimSuffix(l, "1 needs you") + fmt.Sprintf("%d need you", n)
			}
		}
		return l
	}
}

const (
	cmdOpen = iota + 1
	cmdStart
	cmdLogin
	cmdUpdate
	cmdMode
	cmdQuit
	cmdAgent = 100
)

func (a *app) menu() {
	a.mu.Lock()
	line, needs, up, starting, version := a.line(), a.state.Needs, a.up, a.starting != "", a.state.Version
	mode := a.mode
	a.mu.Unlock()
	if len(needs) > 8 {
		needs = needs[:8]
	}
	m, _, _ := pCreatePopupMenu.Call()
	add := func(id int, label string, flags uintptr) {
		pAppendMenu.Call(m, flags, uintptr(id), uintptr(unsafe.Pointer(u16(strings.ReplaceAll(label, "&", "&&")))))
	}
	add(0, line, mfGrayed)
	add(0, "", mfSep)
	for i, n := range needs {
		add(cmdAgent+i, n.Name+": "+n.Text, mfString)
	}
	if len(needs) > 0 {
		add(0, "", mfSep)
	}
	if up {
		add(cmdOpen, "Open Orbyte", mfString)
	} else if !starting {
		add(cmdStart, "Start Orbyte", mfString)
	}
	login := uintptr(mfString)
	if startsWithWindows() {
		login |= mfChecked
	}
	add(cmdLogin, "Start with Windows", login)
	native := uintptr(mfString)
	if mode == modeNative {
		native |= mfChecked
	}
	if starting {
		native |= mfGrayed
	}
	add(cmdMode, "Run agents on Windows, not in WSL (beta)", native)
	if !a.packaged() && Version != "dev" && update.Newer(version, Version) {
		add(cmdUpdate, "Update the Windows app to "+strings.TrimPrefix(version, "v")+"…", mfString)
	}
	add(0, "", mfSep)
	add(cmdQuit, "Quit Orbyte", mfString)
	var p point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	pSetForeground.Call(uintptr(a.wnd))                                                               // else a click elsewhere would not close the menu
	cmd, _, _ := pTrackPopupMenu.Call(m, 0x100|0x2, uintptr(p.X), uintptr(p.Y), 0, uintptr(a.wnd), 0) // TPM_RETURNCMD|TPM_RIGHTBUTTON
	pPostMessage.Call(uintptr(a.wnd), 0, 0, 0)
	pDestroyMenu.Call(m)
	switch c := int(cmd); {
	case c == cmdOpen, c == cmdStart:
		go a.show("")
	case c == cmdLogin:
		if err := setStartsWithWindows(login&mfChecked == 0, a.startCommand()); err != nil {
			go msgBox("That could not be changed: "+err.Error(), mbOK|mbError)
		}
	case c == cmdMode:
		to := modeNative
		if mode == modeNative {
			to = modeWSL
		}
		go a.switchMode(to)
	case c == cmdUpdate:
		shellOpen("open", downloadURL, "")
	case c == cmdQuit:
		go a.quit()
	case c >= cmdAgent && c < cmdAgent+len(needs):
		go a.show(needs[c-cmdAgent].ID)
	}
}

func (a *app) quit() {
	a.mu.Lock()
	n, up, mode := a.state.Running, a.up, a.mode
	a.mu.Unlock()
	if up && n > 0 && mode != modeNative { // on Windows itself they just go on
		what := fmt.Sprintf("%d agents are", n)
		if n == 1 {
			what = "1 agent is"
		}
		if msgBox(what+" running. When Orbyte quits, Windows may shut Linux down and stop them; you can resume them next time.\n\nTo keep them working, close only the window and leave Orbyte in the notification area.\n\nQuit anyway?", mbYesNo|mbQuestion) != idYes {
			return
		}
	}
	if w := boardWindow(); w != 0 {
		pPostMessage.Call(w, wmClose, 0, 0)
	}
	a.quitting = true
	pPostMessage.Call(uintptr(a.wnd), wmQuit, 0, 0)
}

// ---- the daemon

func (a *app) healthy() bool {
	r, err := a.httpc.Get(base + "/api/v1/tray")
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode < 500
}

func wslCommand(args ...string) *exec.Cmd {
	cmd := exec.Command("wsl.exe", args...)
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	cmd.Dir = os.Getenv("USERPROFILE") // not the folder the app was started from
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow}
	return cmd
}

func (a *app) doing(s string) {
	a.mu.Lock()
	a.starting = s
	a.mu.Unlock()
	a.redraw()
}

// connect makes sure the daemon runs in WSL. With ask it may ask you to
// install what is missing; without, it stays quiet.
func (a *app) connect(ask bool) bool {
	a.mu.Lock()
	if a.starting != "" {
		a.mu.Unlock()
		return false // already at it
	}
	a.starting = "starting…"
	a.mu.Unlock()
	a.redraw()
	err := a.start(ask)
	a.mu.Lock()
	a.up = err == nil
	a.mu.Unlock()
	a.doing("")
	if err != nil && ask && err != errDeclined {
		msgBox(err.Error(), mbOK|mbError)
	}
	return err == nil
}

var errDeclined = errors.New("not installed")

func (a *app) start(ask bool) error {
	a.mu.Lock()
	if a.mode == "" {
		a.mode = savedMode()
	}
	mode := a.mode
	a.mu.Unlock()
	if mode == modeNative {
		return a.startNative(ask)
	}
	running := a.healthy()
	out, err := wslCommand("--list", "--quiet").Output()
	distros := wsl.Distros(out)
	if d := os.Getenv("ORBYTE_WSL_DISTRO"); d != "" {
		distros = []string{d}
	}
	if err != nil || len(distros) == 0 {
		if running {
			return nil // a daemon that is not in WSL, such as a development one
		}
		if !ask {
			return errDeclined
		}
		if mode == "" {
			switch a.firstChoice("WSL is not set up on this PC yet.") {
			case modeNative:
				return a.chooseNative()
			case "":
				return errDeclined
			}
		}
		if msgBox("Orbyte runs your agents in WSL, Linux inside Windows, and WSL is not set up on this PC.\n\nSet it up now? Windows asks for permission and installs Ubuntu. Restart the PC afterwards, open Ubuntu once to choose a username, then open Orbyte again.", mbYesNo|mbQuestion) != idYes {
			return errDeclined
		}
		if shellOpen("runas", "wsl.exe", "--install") != nil {
			shellOpen("open", guideURL, "")
		}
		return errDeclined
	}
	a.mu.Lock()
	a.distro = distros[0]
	d := a.distro
	a.mu.Unlock()
	a.keepAwake(d)
	if running {
		return nil
	}
	found, err := wslCommand(wsl.Bash(d, wsl.Find)...).Output()
	if err != nil {
		return fmt.Errorf("Linux (%s) did not start: %v\n%s", d, err, strings.TrimSpace(wsl.Text(found)))
	}
	if !strings.Contains(string(found), "orbyte") {
		if !ask {
			return errDeclined
		}
		if mode == "" {
			switch a.firstChoice("WSL is ready on this PC (" + d + ").") {
			case modeNative:
				a.release()
				a.mu.Lock()
				a.distro = ""
				a.mu.Unlock()
				return a.chooseNative()
			case "":
				return errDeclined
			}
		}
		if msgBox("Orbyte is not in "+d+" yet. Install it there now?\n\nA window shows the progress. It may ask for your Linux password, to install tmux.", mbYesNo|mbQuestion) != idYes {
			return errDeclined
		}
		a.doing("installing…")
		cmd := exec.Command("wsl.exe", wsl.Bash(d, wsl.Install)...)
		cmd.Dir = os.Getenv("USERPROFILE")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: newConsole}
		cmd.Run() //nolint:errcheck // what counts is whether orbyte is there now
		if found, _ = wslCommand(wsl.Bash(d, wsl.Find)...).Output(); !strings.Contains(string(found), "orbyte") {
			return errors.New("Orbyte was not installed in " + d + ". Open it again to retry.")
		}
		a.doing("starting…")
	}
	if out, err := wslCommand(wsl.Bash(d, wsl.Start)...).CombinedOutput(); err != nil {
		return fmt.Errorf("the Orbyte daemon did not start: %v\n%s", err, strings.TrimSpace(wsl.Text(out)))
	}
	for i := 0; i < 60; i++ {
		if a.healthy() {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	log, _ := wslCommand(wsl.Bash(d, wsl.Log)...).Output()
	return errors.New("Orbyte started in " + d + " but Windows cannot reach it at " + base + ".\n\nIts log ends with:\n" + strings.TrimSpace(wsl.Text(log)))
}

// chooseNative remembers the choice and starts on Windows.
func (a *app) chooseNative() error {
	if err := saveMode(modeNative); err != nil {
		return err
	}
	a.mu.Lock()
	a.mode = modeNative
	a.mu.Unlock()
	a.addToPath()
	return a.startNative(true)
}

// keepAwake holds one hidden Linux process, so WSL keeps running.
func (a *app) keepAwake(distro string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hold != nil {
		return
	}
	cmd := wslCommand("-d", distro, "-e", "sleep", "infinity")
	if cmd.Start() != nil {
		return
	}
	a.hold = cmd
	go func() {
		cmd.Wait() //nolint:errcheck
		a.mu.Lock()
		a.hold = nil
		a.mu.Unlock()
	}()
}

func (a *app) release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hold != nil {
		a.hold.Process.Kill() //nolint:errcheck
	}
}

// watch keeps the icon and the menu current, says when an agent starts
// needing you, and starts the daemon again when WSL itself was shut down.
func (a *app) watch() {
	misses := 0
	for ; ; time.Sleep(5 * time.Second) {
		var s trayState
		ok := false
		if r, err := a.httpc.Get(base + "/api/v1/tray"); err == nil {
			ok = r.StatusCode == 200 && json.NewDecoder(r.Body).Decode(&s) == nil
			r.Body.Close()
		}
		a.mu.Lock()
		was, held, busy := a.up, a.hold != nil, a.starting != ""
		if ok {
			misses = 0
			a.up = true
			a.state = s
		} else if misses++; misses >= 3 {
			a.up = false
			a.state = trayState{}
		}
		stale := ok && a.mode == modeNative && Version != "dev" && !a.nudged && update.Newer(Version, s.Version)
		a.nudged = a.nudged || stale
		fresh := a.fresh(s, ok)
		distro, mode := a.distro, a.mode
		a.mu.Unlock()
		a.redraw()
		if stale {
			a.post("/api/v1/restart") // this app was updated: the daemon runs the new version too
		}
		if fresh != nil {
			a.notify(nimModify, fresh)
		}
		if ok && !held && distro != "" {
			a.keepAwake(distro)
		}
		if was && !ok && misses == 3 && !held && !busy && mode != modeNative {
			a.connect(false)
		}
	}
}

// fresh is an agent that needs you now and did not, or asks something else,
// when you are not looking at Orbyte. The first look says nothing. The
// caller holds mu.
func (a *app) fresh(s trayState, ok bool) *trayItem {
	if !ok {
		return nil
	}
	var first *trayItem
	now := map[string]string{}
	for i, n := range s.Needs {
		now[n.ID] = n.Text
		if a.primed && a.seen[n.ID] != n.Text && first == nil && !s.Focused {
			first = &s.Needs[i]
		}
	}
	a.seen, a.primed = now, true
	return first
}

// ---- the window

// show brings the board to the front, starting Orbyte first when it is not
// running, and opens an agent in it.
func (a *app) show(agent string) {
	if !a.healthy() && !a.connect(true) {
		return
	}
	a.openBoard(agent)
}

// openBoard shows Orbyte's window, with an agent open in it. It may be called
// from any goroutine: the window belongs to the message loop.
func (a *app) openBoard(agent string) {
	if a.noWebview.Load() {
		a.openInBrowser(agent)
		return
	}
	a.mu.Lock()
	if agent != "" {
		a.want = agent
	}
	a.mu.Unlock()
	pPostMessage.Call(uintptr(a.wnd), wmBoard, 0, 0)
}

// openInBrowser shows the board in Edge's or Chrome's app mode, or in a
// browser tab, on a PC without WebView2.
func (a *app) openInBrowser(agent string) {
	if w := boardWindow(); w != 0 {
		if r, _, _ := pIsIconic.Call(w); r != 0 {
			pShowWindow.Call(w, 9) // SW_RESTORE
		}
		pSetForeground.Call(w)
		if agent != "" {
			b, _ := json.Marshal(map[string]string{"id": agent})
			if r, err := a.httpc.Post(base+"/api/v1/ui/open", "application/json", bytes.NewReader(b)); err == nil {
				r.Body.Close()
			}
		}
		return
	}
	url := base + "/"
	if agent != "" {
		url += "#agent=" + agent
	}
	if b := findBrowser(); b != "" {
		profile := filepath.Join(os.Getenv("LOCALAPPDATA"), "Orbyte", "window")
		cmd := edge(b, url, profile)
		if cmd.Start() == nil {
			go cmd.Wait() //nolint:errcheck
			return
		}
	}
	shellOpen("open", url, "")
}

func edge(bin, url, profile string) *exec.Cmd {
	return exec.Command(bin, "--app="+url, "--user-data-dir="+profile, "--window-size=1440,900", "--no-first-run", "--no-default-browser-check")
}

// boardWindow is the board's open window in Edge or Chrome, or 0. An app window's title is only
// the page's; a browser tab's also names the browser.
func boardWindow() uintptr {
	var w uintptr
	for {
		w, _, _ = pFindWindowEx.Call(0, w, uintptr(unsafe.Pointer(u16("Chrome_WidgetWin_1"))), uintptr(unsafe.Pointer(u16("Orbyte"))))
		if w == 0 {
			return 0
		}
		if r, _, _ := pIsWindowVisible.Call(w); r != 0 {
			return w
		}
	}
}

// findBrowser is Edge, which every Windows has, or Chrome.
func findBrowser() string {
	for _, rel := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
			if d := os.Getenv(env); d != "" {
				p := filepath.Join(d, rel)
				if _, err := os.Stat(p); err == nil {
					return p
				}
			}
		}
	}
	return ""
}
