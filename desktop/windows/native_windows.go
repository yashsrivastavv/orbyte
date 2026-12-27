package main

// Running the daemon and the agents on Windows itself (beta), next to
// running them in WSL. Which one is yours to choose; WSL until you do.

import (
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/yashsrivastavv/orbyte/internal/sys"
)

const (
	modeWSL    = "wsl"
	modeNative = "native"
	gitURL     = "https://git-scm.com/downloads/win"
	claudeURL  = "https://docs.claude.com/en/docs/claude-code"
)

func dataDir() string {
	if d := os.Getenv("ORBYTE_DATA_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("USERPROFILE"), ".orbyte")
}

func modeFile() string { return filepath.Join(dataDir(), "windows-mode") }

// savedMode is where you chose to run the agents, or "" before you did.
func savedMode() string {
	m := os.Getenv("ORBYTE_WINDOWS_MODE")
	if m == "" {
		b, _ := os.ReadFile(modeFile())
		m = strings.TrimSpace(string(b))
	}
	if m == modeWSL || m == modeNative {
		return m
	}
	return ""
}

func saveMode(m string) error {
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(modeFile(), []byte(m+"\n"), 0o600)
}

// daemonExe is the orbyte that comes with this app.
func (a *app) daemonExe() string { return filepath.Join(filepath.Dir(a.exe), "bin", "orbyte.exe") }

// startNative starts the daemon on Windows, in the background. It goes on
// when this app quits, as on a Mac.
func (a *app) startNative(ask bool) error {
	exe := a.daemonExe()
	if _, err := os.Stat(exe); err != nil {
		return errors.New("Orbyte's own files are incomplete: install it again")
	}
	if a.healthy() {
		return nil // one that is out of date restarts itself: see watch
	}
	// Your environment as it is now: Git or Claude Code may have been
	// installed after you signed in.
	env, err := sys.UserEnv()
	if err != nil {
		env = os.Environ()
	}
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, "PATH") {
			os.Setenv("PATH", v)
		}
	}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "ORBYTE_") {
			env = append(env, kv)
		}
	}
	if _, err := exec.LookPath("git.exe"); err != nil {
		if ask && choose("Orbyte needs Git for Windows", "Each agent works in its own Git worktree. Install Git for Windows, then open Orbyte again.", "Get Git for Windows") == 0 {
			shellOpen("open", gitURL, "")
		}
		return errDeclined
	}
	if _, err := exec.LookPath("claude"); err != nil && ask {
		switch choose("Claude Code is not installed on Windows", "Orbyte's agents run on Claude Code. One installed inside WSL does not count here. Install it, sign in once, then restart Orbyte.", "Get Claude Code", "Open Orbyte anyway") {
		case 0:
			shellOpen("open", claudeURL, "")
			return errDeclined
		case -1:
			return errDeclined
		}
	}
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return err
	}
	logPath := filepath.Join(dataDir(), "app-daemon.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(exe, "start")
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr, cmd.SysProcAttr = env, os.Getenv("USERPROFILE"), log, log, sys.Detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan struct{})
	go func() { cmd.Wait(); close(ended) }() //nolint:errcheck
	for i := 0; i < 60; i++ {
		if a.healthy() {
			return nil
		}
		select {
		case <-ended:
			return errors.New("Orbyte's daemon did not start.\n\n" + tail(logPath, 600))
		case <-time.After(500 * time.Millisecond):
		}
	}
	return errors.New("Orbyte's daemon does not answer at " + base + ".\n\n" + tail(logPath, 600))
}

func tail(path string, n int) string {
	b, _ := os.ReadFile(path)
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return "Its log ends with:\n" + strings.TrimSpace(string(b))
}

// firstChoice asks where the agents run, once, when WSL is not ready to run
// them already.
func (a *app) firstChoice(wslState string) string {
	switch choose("Where should your agents run?", wslState+"\n\nYou can change this later from Orbyte's icon next to the clock.",
		"In WSL (recommended)\nLinux inside Windows. The well-tried way.",
		"On Windows (beta)\nNothing else to set up. Uses the Git and Claude Code installed in Windows.") {
	case 0:
		return modeWSL
	case 1:
		return modeNative
	}
	return ""
}

// switchMode moves Orbyte between WSL and Windows. The two are separate
// Orbytes: each has its own agents, history and settings.
func (a *app) switchMode(to string) {
	a.mu.Lock()
	n, from, busy := a.state.Running, a.mode, a.starting != ""
	a.mu.Unlock()
	if from == to || busy {
		return
	}
	where, text := "on Windows (beta)", "Agents then use the Git and Claude Code installed in Windows, and work on repositories on your Windows disk."
	if to == modeWSL {
		where, text = "in WSL", "Agents then use the Git and Claude Code installed inside WSL."
	}
	text += " It is a separate Orbyte with its own agents, history and settings. The ones you have now stay where they are, for when you switch back."
	if n > 0 {
		text += "\n\nAgents are running now. Orbyte stops looking after them until you switch back, and ones in WSL may stop."
	}
	if choose("Run agents "+where+"?", text, "Switch") != 0 {
		return
	}
	a.stopDaemon()
	a.release()
	if err := saveMode(to); err != nil {
		msgBox("That could not be saved: "+err.Error(), mbOK|mbError)
		return
	}
	a.mu.Lock()
	a.mode, a.distro, a.up, a.state, a.primed = to, "", false, trayState{}, false
	a.mu.Unlock()
	if to == modeNative {
		a.addToPath()
	}
	a.show("")
}

func (a *app) stopDaemon() {
	a.post("/api/v1/shutdown")
	for i := 0; i < 40 && a.healthy(); i++ {
		time.Sleep(250 * time.Millisecond)
	}
}

func (a *app) post(path string) bool {
	r, err := a.httpc.Post(base+path, "application/json", strings.NewReader("{}"))
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode < 300
}

// packaged reports whether this copy came from the Microsoft Store, which
// installs and updates it.
func (a *app) packaged() bool {
	return strings.Contains(strings.ToLower(a.exe), `\windowsapps\`)
}

// startCommand is what Windows runs at sign-in. The Store's copy lives in a
// folder named after its version, so there it is the app's fixed name, which
// cannot carry --background: see justSignedIn.
func (a *app) startCommand() string {
	if id := storeAppID(a.exe); id != "" {
		return `explorer.exe shell:AppsFolder\` + id
	}
	return `"` + a.exe + `" --background`
}

// storeAppID is the app's name to Windows, from the folder the Store puts it
// in: ...\WindowsApps\<name>_<version>_<cpu>__<publisher>\Orbyte.exe.
func storeAppID(exe string) string {
	dir := filepath.Dir(exe)
	if !strings.EqualFold(filepath.Base(filepath.Dir(dir)), "WindowsApps") {
		return ""
	}
	name, rest, ok := strings.Cut(filepath.Base(dir), "_")
	i := strings.LastIndex(rest, "__")
	if !ok || i < 0 {
		return ""
	}
	return name + "_" + rest[i+2:] + "!Orbyte"
}

// justSignedIn reports whether the desktop came up in the last two minutes.
// The Store's copy then starts as its icon only, when it starts with Windows.
// Opening it by hand in that time still shows the window: that is a second
// start.
func justSignedIn() bool {
	w, _, _ := pShellWindow.Call()
	var pid uint32
	pWindowThreadPID.Call(w, uintptr(unsafe.Pointer(&pid)))
	h, err := syscall.OpenProcess(0x1000, false, pid) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var created, exit, kernel, user syscall.Filetime
	if syscall.GetProcessTimes(h, &created, &exit, &kernel, &user) != nil {
		return false
	}
	return time.Since(time.Unix(0, created.Nanoseconds())) < 2*time.Minute
}

// addToPath lets you type `orbyte` in a terminal. The Store's copy has that
// from its manifest.
func (a *app) addToPath() {
	if a.packaged() {
		return
	}
	dir := filepath.Dir(a.daemonExe())
	path, kind := userPath()
	for _, p := range filepath.SplitList(path) {
		if strings.EqualFold(strings.TrimRight(p, `\`), dir) {
			return
		}
	}
	setUserPath(strings.TrimRight(path, ";")+";"+dir, kind)
}

func (a *app) removeFromPath() {
	dir := filepath.Dir(a.daemonExe())
	path, kind := userPath()
	var keep []string
	for _, p := range strings.Split(path, ";") {
		if !strings.EqualFold(strings.TrimRight(p, `\`), dir) {
			keep = append(keep, p)
		}
	}
	if now := strings.Join(keep, ";"); now != path {
		setUserPath(now, kind)
	}
}

func userPath() (string, uint32) {
	var k syscall.Handle
	if syscall.RegOpenKeyEx(currentUser, u16("Environment"), 0, syscall.KEY_READ, &k) != nil {
		return "", syscall.REG_EXPAND_SZ
	}
	defer syscall.RegCloseKey(k)
	var kind, size uint32
	if syscall.RegQueryValueEx(k, u16("Path"), nil, &kind, nil, &size) != nil || size < 2 {
		return "", syscall.REG_EXPAND_SZ
	}
	buf := make([]uint16, size/2+1)
	if syscall.RegQueryValueEx(k, u16("Path"), nil, &kind, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil {
		return "", 0 // it is there but cannot be read: leave it alone
	}
	return syscall.UTF16ToString(buf), kind
}

func setUserPath(path string, kind uint32) {
	if kind != syscall.REG_SZ && kind != syscall.REG_EXPAND_SZ {
		return
	}
	var k syscall.Handle
	if syscall.RegOpenKeyEx(currentUser, u16("Environment"), 0, syscall.KEY_WRITE, &k) != nil {
		return
	}
	defer syscall.RegCloseKey(k)
	v, err := syscall.UTF16FromString(strings.TrimLeft(path, ";"))
	if err != nil {
		return
	}
	pRegSetValue.Call(uintptr(k), uintptr(unsafe.Pointer(u16("Path"))), 0, uintptr(kind), uintptr(unsafe.Pointer(&v[0])), uintptr(len(v)*2))
	// Tell Explorer, so terminals opened from now on have it.
	pSendMessageTimeout.Call(0xffff, 0x001A, 0, uintptr(unsafe.Pointer(u16("Environment"))), 2, 2000, 0)
}

// uninstall is what the uninstaller runs: it stops the daemon and the agents
// that run from this folder, and leaves your data and repositories.
func (a *app) uninstall() {
	if savedMode() == modeNative {
		a.stopDaemon()
	}
	endProgramsIn(filepath.Dir(a.daemonExe()))
	a.removeFromPath()
	setStartsWithWindows(false, "") //nolint:errcheck // it may not have been on
}

// endProgramsIn ends the programs that run from dir.
func endProgramsIn(dir string) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer syscall.CloseHandle(snap)
	var e syscall.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = syscall.Process32First(snap, &e); err == nil; err = syscall.Process32Next(snap, &e) {
		h, err := syscall.OpenProcess(0x1000|syscall.PROCESS_TERMINATE, false, e.ProcessID)
		if err != nil {
			continue
		}
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		if r, _, _ := pProcessImage.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r != 0 &&
			strings.EqualFold(filepath.Dir(syscall.UTF16ToString(buf[:n])), dir) {
			_ = syscall.TerminateProcess(h, 0)
		}
		syscall.CloseHandle(h)
	}
}

// choose shows a question with a button for each option ("Title" or
// "Title\nexplanation") and returns which was picked, or -1.
func choose(title, text string, options ...string) int {
	if pTaskDialog.Find() != nil {
		// No task dialogs (the tests' program has no manifest): plain Yes.
		if len(options) == 1 && msgBox(title+"\n\n"+text, mbYesNo|mbQuestion) == idYes {
			return 0
		}
		return -1
	}
	const first = 100
	ptr := func(p *uint16) uint64 { return uint64(uintptr(unsafe.Pointer(p))) }
	keep := []*uint16{u16("Orbyte"), u16(title), u16(text)}
	buttons := make([]byte, 12*len(options)) // TASKDIALOG_BUTTON, packed
	for i, o := range options {
		p := u16(o)
		keep = append(keep, p)
		binary.LittleEndian.PutUint32(buttons[12*i:], uint32(first+i))
		binary.LittleEndian.PutUint64(buttons[12*i+4:], ptr(p))
	}
	inst, _, _ := pGetModuleHandle.Call(0)
	var c [160]byte // TASKDIALOGCONFIG, packed
	u32 := func(at int, v uint32) { binary.LittleEndian.PutUint32(c[at:], v) }
	u64 := func(at int, v uint64) { binary.LittleEndian.PutUint64(c[at:], v) }
	u32(0, uint32(len(c)))
	u64(12, uint64(inst))
	u32(20, 0x8|0x10|0x1000000) // can be closed, options as big buttons, size to content
	u32(24, 0x8)                // Cancel
	u64(28, ptr(keep[0]))
	u64(36, 1) // Orbyte's icon
	u64(44, ptr(keep[1]))
	u64(52, ptr(keep[2]))
	u32(60, uint32(len(options)))
	u64(64, uint64(uintptr(unsafe.Pointer(&buttons[0]))))
	var picked int32
	r, _, _ := pTaskDialog.Call(uintptr(unsafe.Pointer(&c[0])), uintptr(unsafe.Pointer(&picked)), 0, 0)
	runtime.KeepAlive(keep)
	runtime.KeepAlive(buttons)
	if r != 0 || int(picked) < first {
		return -1
	}
	return int(picked) - first
}
