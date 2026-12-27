package sys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	userenv          = syscall.NewLazyDLL("userenv.dll")
	pMemoryInfo      = kernel32.NewProc("K32GetProcessMemoryInfo")
	pCreateEnvBlock  = userenv.NewProc("CreateEnvironmentBlock")
	pDestroyEnvBlock = userenv.NewProc("DestroyEnvironmentBlock")
)

// shellPath uses forward slashes, which Git Bash and PowerShell both take,
// and Windows' short name for a folder with a space in it: quoting the
// program would mean two different things to the two shells.
func shellPath(exe string) string {
	if strings.ContainsAny(exe, " ()&'$`") {
		if p, err := syscall.UTF16PtrFromString(exe); err == nil {
			buf := make([]uint16, 1024)
			if n, err := syscall.GetShortPathName(p, &buf[0], uint32(len(buf))); err == nil && n > 0 && int(n) < len(buf) {
				exe = syscall.UTF16ToString(buf[:n])
			}
		}
	}
	exe = filepath.ToSlash(exe)
	if strings.ContainsAny(exe, " ()&'$`") {
		return `"` + exe + `"`
	}
	return exe
}

// Detached makes a program outlive Orbyte, with no console window.
func Detached() *syscall.SysProcAttr {
	const noWindow, newGroup = 0x08000000, 0x00000200
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow | newGroup}
}

// Restart starts exe in the background; the caller then ends this process.
// Windows cannot replace a running process with another.
func Restart(exe string, args, env []string) error {
	cmd := exec.Command(exe, args[1:]...)
	cmd.Env, cmd.Stdout, cmd.Stderr, cmd.SysProcAttr = env, os.Stdout, os.Stderr, Detached()
	return cmd.Start()
}

// Processes lists every process: its id, its parent's and its memory in KiB,
// one per line.
func Processes(context.Context) ([]byte, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)
	var e syscall.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var b bytes.Buffer
	for err = syscall.Process32First(snap, &e); err == nil; err = syscall.Process32Next(snap, &e) {
		fmt.Fprintln(&b, e.ProcessID, e.ParentProcessID, memory(e.ProcessID)/1024)
	}
	return b.Bytes(), nil
}

func memory(pid uint32) uint64 {
	h, err := syscall.OpenProcess(0x1000, false, pid) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return 0
	}
	defer syscall.CloseHandle(h)
	var m struct { // PROCESS_MEMORY_COUNTERS
		cb, faults       uint32
		peak, workingSet uintptr
		rest             [6]uintptr
	}
	m.cb = uint32(unsafe.Sizeof(m))
	if r, _, _ := pMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); r == 0 {
		return 0
	}
	return uint64(m.workingSet)
}

// UserEnv is the environment a program you start now would get: variables
// you added since Orbyte started included.
func UserEnv() ([]string, error) {
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		return nil, err
	}
	var tok syscall.Token
	if err := syscall.OpenProcessToken(self, syscall.TOKEN_QUERY|syscall.TOKEN_DUPLICATE, &tok); err != nil {
		return nil, err
	}
	defer tok.Close()
	var block *uint16
	if r, _, err := pCreateEnvBlock.Call(uintptr(unsafe.Pointer(&block)), uintptr(tok), 0); r == 0 {
		return nil, err
	}
	defer pDestroyEnvBlock.Call(uintptr(unsafe.Pointer(block)))
	var env []string
	for p := unsafe.Pointer(block); ; {
		n := 0
		for *(*uint16)(unsafe.Add(p, n*2)) != 0 {
			n++
		}
		if n == 0 {
			break
		}
		env = append(env, syscall.UTF16ToString(unsafe.Slice((*uint16)(p), n)))
		p = unsafe.Add(p, (n+1)*2)
	}
	if len(env) == 0 {
		return nil, errors.New("Windows gave an empty environment")
	}
	return env, nil
}
