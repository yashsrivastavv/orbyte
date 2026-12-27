package ptyhost

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	pCreatePseudo    = kernel32.NewProc("CreatePseudoConsole")
	pResizePseudo    = kernel32.NewProc("ResizePseudoConsole")
	pClosePseudo     = kernel32.NewProc("ClosePseudoConsole")
	pInitAttrs       = kernel32.NewProc("InitializeProcThreadAttributeList")
	pUpdateAttr      = kernel32.NewProc("UpdateProcThreadAttribute")
	pCreateProcess   = kernel32.NewProc("CreateProcessW")
	pCreateJob       = kernel32.NewProc("CreateJobObjectW")
	pSetJobInfo      = kernel32.NewProc("SetInformationJobObject")
	pAssignJob       = kernel32.NewProc("AssignProcessToJobObject")
	pGetConsoleMode  = kernel32.NewProc("GetConsoleMode")
	pSetConsoleMode  = kernel32.NewProc("SetConsoleMode")
	pGetConsoleInfo  = kernel32.NewProc("GetConsoleScreenBufferInfo")
	pSetConsoleCP    = kernel32.NewProc("SetConsoleCP")
	pSetConsoleOutCP = kernel32.NewProc("SetConsoleOutputCP")
)

const (
	attrPseudoConsole   = 0x00020016
	extendedStartupInfo = 0x00080000
	unicodeEnvironment  = 0x00000400
	createNoWindow      = 0x08000000
	newProcessGroup     = 0x00000200
	breakawayFromJob    = 0x01000000
)

type startupInfoEx struct {
	syscall.StartupInfo
	attrs *byte
}

type conPTY struct {
	console   uintptr
	in, out   *os.File
	proc      syscall.Handle
	pid       int
	gone      chan struct{}
	mu        sync.Mutex // guards console against use after it is closed
	closeOnce sync.Once
}

func coord(cols, rows int) uintptr { return uintptr(uint32(uint16(cols)) | uint32(uint16(rows))<<16) }

// holdTree puts this host in a job that ends with it, so whatever the agent
// started (servers, watchers) goes when the agent's terminal does.
func holdTree() {
	job, _, _ := pCreateJob.Call(0, 0)
	if job == 0 {
		return
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION, with KILL_ON_JOB_CLOSE set.
	var info [144]byte
	*(*uint32)(unsafe.Pointer(&info[16])) = 0x2000
	pSetJobInfo.Call(job, 9, uintptr(unsafe.Pointer(&info[0])), uintptr(len(info)))
	self, _ := syscall.GetCurrentProcess()
	pAssignJob.Call(job, uintptr(self)) // the handle stays open until this process ends
}

func start(argv []string, dir string, cols, rows int) (terminal, error) {
	holdTree()
	var inR, inW, outR, outW syscall.Handle
	if err := syscall.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, err
	}
	if err := syscall.CreatePipe(&outR, &outW, nil, 0); err != nil {
		return nil, err
	}
	p := &conPTY{gone: make(chan struct{}), in: os.NewFile(uintptr(inW), "in"), out: os.NewFile(uintptr(outR), "out")}
	if pCreatePseudo.Find() != nil {
		return nil, errors.New("this needs Windows 10 version 1809 or newer")
	}
	hr, _, _ := pCreatePseudo.Call(coord(cols, rows), uintptr(inR), uintptr(outW), 0, uintptr(unsafe.Pointer(&p.console)))
	syscall.CloseHandle(inR)
	syscall.CloseHandle(outW)
	if hr != 0 {
		return nil, fmt.Errorf("CreatePseudoConsole: error %#x", uint32(hr))
	}
	var size uintptr
	pInitAttrs.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	attrs := make([]byte, size)
	if r, _, err := pInitAttrs.Call(uintptr(unsafe.Pointer(&attrs[0])), 1, 0, uintptr(unsafe.Pointer(&size))); r == 0 {
		return nil, err
	}
	if r, _, err := pUpdateAttr.Call(uintptr(unsafe.Pointer(&attrs[0])), 0, attrPseudoConsole, p.console, unsafe.Sizeof(p.console), 0, 0); r == 0 {
		return nil, err
	}
	si := startupInfoEx{attrs: &attrs[0]}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Say "no standard handles", or the child would get this process's pipes
	// instead of the pseudo console.
	si.Flags = syscall.STARTF_USESTDHANDLES
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = syscall.EscapeArg(a)
	}
	line := strings.Join(words, " ")
	if len(line) > 32000 {
		return nil, errors.New("the task is too long to pass to the agent on Windows: shorten it, or send the rest as a message")
	}
	app, err := syscall.UTF16PtrFromString(argv[0])
	if err != nil {
		return nil, err
	}
	cl, err := syscall.UTF16FromString(line)
	if err != nil {
		return nil, err
	}
	var cwd *uint16
	if dir != "" {
		if cwd, err = syscall.UTF16PtrFromString(dir); err != nil {
			return nil, err
		}
	}
	env, err := envBlock(os.Environ())
	if err != nil {
		return nil, err
	}
	var pi syscall.ProcessInformation
	r, _, e := pCreateProcess.Call(uintptr(unsafe.Pointer(app)), uintptr(unsafe.Pointer(&cl[0])), 0, 0, 0,
		extendedStartupInfo|unicodeEnvironment, uintptr(unsafe.Pointer(&env[0])), uintptr(unsafe.Pointer(cwd)),
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		return nil, e
	}
	syscall.CloseHandle(pi.Thread)
	p.proc, p.pid = pi.Process, int(pi.ProcessId)
	go func() {
		_, _ = syscall.WaitForSingleObject(p.proc, syscall.INFINITE)
		close(p.gone)
		// Its last output is still on the way; closing the console then ends
		// the read.
		time.Sleep(300 * time.Millisecond)
		p.Close()
	}()
	return p, nil
}

// envBlock is env as CreateProcess wants it: NAME=value, each ended by a
// zero, one more at the end.
func envBlock(env []string) ([]uint16, error) {
	var b []uint16
	for _, kv := range env {
		u, err := syscall.UTF16FromString(kv)
		if err != nil {
			return nil, err
		}
		b = append(b, u...)
	}
	return append(b, 0), nil
}

func (p *conPTY) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *conPTY) Write(b []byte) (int, error) { return p.in.Write(b) }
func (p *conPTY) PID() int                    { return p.pid }
func (p *conPTY) Wait()                       { <-p.gone }

func (p *conPTY) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.console == 0 {
		return nil
	}
	if hr, _, _ := pResizePseudo.Call(p.console, coord(cols, rows)); hr != 0 {
		return fmt.Errorf("ResizePseudoConsole: error %#x", uint32(hr))
	}
	return nil
}

// Close closes the console, which ends the programs in it.
func (p *conPTY) Close() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		c := p.console
		p.console = 0
		p.mu.Unlock()
		done := make(chan struct{})
		go func() { pClosePseudo.Call(c); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		select {
		case <-p.gone:
		case <-time.After(2 * time.Second):
			_ = syscall.TerminateProcess(p.proc, 1)
		}
		p.in.Close()
		p.out.Close()
	})
}

// shim is the line of an npm .cmd file that names the real program.
var shim = regexp.MustCompile(`(?i)"%(?:~dp0|dp0%)\\?([^"%]+\.(?:js|cjs|mjs|exe))"\s+%\*`)

// resolve finds the program to run. npm installs commands as .cmd files, and
// those pass their arguments through cmd.exe, which would run parts of a
// task's text as commands. So Orbyte runs what the file points to instead.
func resolve(argv []string) ([]string, error) {
	p, err := exec.LookPath(argv[0])
	if err != nil {
		return nil, err
	}
	if p, err = filepath.Abs(p); err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(p)) {
	case ".cmd", ".bat":
	default:
		return append([]string{p}, argv[1:]...), nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	m := shim.FindStringSubmatch(string(raw))
	if m == nil {
		return nil, fmt.Errorf("%s is a batch file, which cannot take a task safely: install the agent's .exe, or with npm", p)
	}
	target := filepath.Join(filepath.Dir(p), m[1])
	if strings.EqualFold(filepath.Ext(target), ".exe") {
		return append([]string{target}, argv[1:]...), nil
	}
	node := filepath.Join(filepath.Dir(p), "node.exe")
	if _, err := os.Stat(node); err != nil {
		if node, err = exec.LookPath("node.exe"); err != nil {
			return nil, errors.New("Node.js is not on your PATH, and " + filepath.Base(p) + " needs it")
		}
	}
	return append([]string{node, target}, argv[1:]...), nil
}

// detached are the ways to start a host so that it outlives Orbyte: outside
// any job Orbyte is in, or, where that is not allowed, in it.
func detached() []*syscall.SysProcAttr {
	return []*syscall.SysProcAttr{
		{HideWindow: true, CreationFlags: createNoWindow | newProcessGroup | breakawayFromJob},
		{HideWindow: true, CreationFlags: createNoWindow | newProcessGroup},
	}
}

type console struct{ in, out uint32 }

func openConsole() (*console, error) {
	c := &console{}
	if r, _, err := pGetConsoleMode.Call(uintptr(syscall.Stdin), uintptr(unsafe.Pointer(&c.in))); r == 0 {
		return nil, err
	}
	if r, _, err := pGetConsoleMode.Call(uintptr(syscall.Stdout), uintptr(unsafe.Pointer(&c.out))); r == 0 {
		return nil, err
	}
	return c, nil
}

func (c *console) raw() {
	pSetConsoleCP.Call(65001)
	pSetConsoleOutCP.Call(65001)
	pSetConsoleMode.Call(uintptr(syscall.Stdin), 0x0200)           // keys as escape sequences, nothing else
	pSetConsoleMode.Call(uintptr(syscall.Stdout), 0x1|0x2|0x4|0x8) // processed, wrap, escape sequences, no extra CR
}

func (c *console) restore() {
	pSetConsoleMode.Call(uintptr(syscall.Stdin), uintptr(c.in))
	pSetConsoleMode.Call(uintptr(syscall.Stdout), uintptr(c.out))
}

func (c *console) size() (int, int) {
	var b struct {
		sizeX, sizeY, curX, curY int16
		attrs                    uint16
		left, top, right, bottom int16
		maxX, maxY               int16
	}
	if r, _, _ := pGetConsoleInfo.Call(uintptr(syscall.Stdout), uintptr(unsafe.Pointer(&b))); r == 0 {
		return cols, rows
	}
	return int(b.right-b.left) + 1, int(b.bottom-b.top) + 1
}
