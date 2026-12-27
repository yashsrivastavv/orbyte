package main

// The few Windows calls the app needs, straight from the system's DLLs.

import (
	"errors"
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	comctl32 = syscall.NewLazyDLL("comctl32.dll")

	pTaskDialog         = comctl32.NewProc("TaskDialogIndirect")
	pShellWindow        = user32.NewProc("GetShellWindow")
	pProcessImage       = kernel32.NewProc("QueryFullProcessImageNameW")
	pSendMessageTimeout = user32.NewProc("SendMessageTimeoutW")

	pRegisterClass     = user32.NewProc("RegisterClassExW")
	pCreateWindow      = user32.NewProc("CreateWindowExW")
	pDefWindowProc     = user32.NewProc("DefWindowProcW")
	pDestroyWindow     = user32.NewProc("DestroyWindow")
	pGetMessage        = user32.NewProc("GetMessageW")
	pTranslateMessage  = user32.NewProc("TranslateMessage")
	pDispatchMessage   = user32.NewProc("DispatchMessageW")
	pPostMessage       = user32.NewProc("PostMessageW")
	pPostQuit          = user32.NewProc("PostQuitMessage")
	pRegisterMessage   = user32.NewProc("RegisterWindowMessageW")
	pLoadImage         = user32.NewProc("LoadImageW")
	pMetrics           = user32.NewProc("GetSystemMetrics")
	pMessageBox        = user32.NewProc("MessageBoxW")
	pFindWindow        = user32.NewProc("FindWindowW")
	pFindWindowEx      = user32.NewProc("FindWindowExW")
	pIsWindowVisible   = user32.NewProc("IsWindowVisible")
	pIsIconic          = user32.NewProc("IsIconic")
	pShowWindow        = user32.NewProc("ShowWindow")
	pSetForeground     = user32.NewProc("SetForegroundWindow")
	pAllowForeground   = user32.NewProc("AllowSetForegroundWindow")
	pWindowThreadPID   = user32.NewProc("GetWindowThreadProcessId")
	pCreatePopupMenu   = user32.NewProc("CreatePopupMenu")
	pAppendMenu        = user32.NewProc("AppendMenuW")
	pTrackPopupMenu    = user32.NewProc("TrackPopupMenu")
	pDestroyMenu       = user32.NewProc("DestroyMenu")
	pGetCursorPos      = user32.NewProc("GetCursorPos")
	pNotifyIcon        = shell32.NewProc("Shell_NotifyIconW")
	pShellExecute      = shell32.NewProc("ShellExecuteW")
	pCreateMutex       = kernel32.NewProc("CreateMutexW")
	pGetModuleHandle   = kernel32.NewProc("GetModuleHandleW")
	pRegCreateKey      = advapi32.NewProc("RegCreateKeyExW")
	pRegSetValue       = advapi32.NewProc("RegSetValueExW")
	pRegDeleteValue    = advapi32.NewProc("RegDeleteValueW")
	errAlreadyExists   = syscall.Errno(183)
	windowClass        = "OrbyteTray"
	wmTaskbarCreated   uint32 // Explorer restarted: the icon must be added again
	currentUser        = syscall.Handle(syscall.HKEY_CURRENT_USER)
	runKey, runKeyName = `Software\Microsoft\Windows\CurrentVersion\Run`, "Orbyte"
)

const (
	wmDestroy    = 0x0002
	wmClose      = 0x0010
	wmLButtonUp  = 0x0202
	wmRButtonUp  = 0x0205
	wmTray       = 0x8001 // WM_APP+1: the icon was clicked
	wmShow       = 0x8002 // Orbyte was started a second time
	wmRedraw     = 0x8003 // the state changed: icon and tooltip
	wmQuit       = 0x8004
	balloonClick = 0x0405 // NIN_BALLOONUSERCLICK

	nimAdd, nimModify, nimDelete = 0, 1, 2
	nifMessage, nifIcon, nifTip  = 1, 2, 4
	nifInfo                      = 0x10
	niifUserLargeIcon            = 0x24

	mbOK, mbYesNo        = 0, 4
	mbError, mbQuestion  = 0x10, 0x20
	mbInfo, mbForeground = 0x40, 0x10000
	idYes                = 6
	mfString, mfGrayed   = 0, 1
	mfChecked, mfSep     = 8, 0x800
)

type wndClass struct {
	Size, Style                        uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background syscall.Handle
	MenuName, ClassName                *uint16
	IconSm                             syscall.Handle
}

type point struct{ X, Y int32 }

type message struct {
	Wnd     syscall.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

// notifyIcon is NOTIFYICONDATAW.
type notifyIcon struct {
	Size            uint32
	Wnd             syscall.Handle
	ID, Flags, Call uint32
	Icon            syscall.Handle
	Tip             [128]uint16
	State, Mask     uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUID            [16]byte
	BalloonIcon     syscall.Handle
}

func u16(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

// put copies s into a fixed text field, cut to fit.
func put(dst []uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		u = []uint16{0}
	}
	if len(u) > len(dst) {
		u = u[:len(dst)]
	}
	copy(dst, u)
	dst[len(dst)-1] = 0
}

func msgBox(text string, flags uintptr) uintptr {
	r, _, _ := pMessageBox.Call(0, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16("Orbyte"))), flags|mbForeground)
	return r
}

func shellOpen(verb, file, args string) error {
	r, _, _ := pShellExecute.Call(0, uintptr(unsafe.Pointer(u16(verb))), uintptr(unsafe.Pointer(u16(file))), uintptr(unsafe.Pointer(u16(args))), 0, 1)
	if r <= 32 {
		return errors.New("Windows could not open " + file)
	}
	return nil
}

// openRun opens the list of programs that start when you sign in, making it
// first on an account that never had one.
func openRun(access uint32) (syscall.Handle, error) {
	var k syscall.Handle
	r, _, _ := pRegCreateKey.Call(uintptr(currentUser), uintptr(unsafe.Pointer(u16(runKey))), 0, 0, 0, uintptr(access), 0, uintptr(unsafe.Pointer(&k)), 0)
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return k, nil
}

// startsWithWindows reports whether Orbyte opens when you sign in.
func startsWithWindows() bool {
	k, err := openRun(syscall.KEY_READ)
	if err != nil {
		return false
	}
	defer syscall.RegCloseKey(k)
	return syscall.RegQueryValueEx(k, u16(runKeyName), nil, nil, nil, nil) == nil
}

func setStartsWithWindows(on bool, command string) error {
	k, err := openRun(syscall.KEY_WRITE)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(k)
	if !on {
		if r, _, _ := pRegDeleteValue.Call(uintptr(k), uintptr(unsafe.Pointer(u16(runKeyName)))); r != 0 {
			return syscall.Errno(r)
		}
		return nil
	}
	v, err := syscall.UTF16FromString(command)
	if err != nil {
		return err
	}
	r, _, _ := pRegSetValue.Call(uintptr(k), uintptr(unsafe.Pointer(u16(runKeyName))), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&v[0])), uintptr(len(v)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}
