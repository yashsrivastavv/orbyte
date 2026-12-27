package ptyhost

// The Linux side exists to run Orbyte's whole test suite against the host
// (ORBYTE_RUNTIME=host); Linux and macOS use tmux.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

type unixPTY struct {
	*os.File
	cmd  *exec.Cmd
	gone chan struct{}
}

func ioctl(fd uintptr, req uint, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(req), uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

type winsize struct{ rows, cols, x, y uint16 }

func resolve(argv []string) ([]string, error) {
	p, err := exec.LookPath(argv[0])
	if err != nil {
		return nil, err
	}
	return append([]string{p}, argv[1:]...), nil
}

func start(argv []string, dir string, cols, rows int) (terminal, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	var n, unlock int32
	if err := errors.Join(ioctl(m.Fd(), syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)), ioctl(m.Fd(), syscall.TIOCGPTN, unsafe.Pointer(&n))); err != nil {
		return nil, err
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	p := &unixPTY{File: m, gone: make(chan struct{})}
	if err := p.Resize(cols, rows); err != nil {
		return nil, err
	}
	p.cmd = exec.Command(argv[0], argv[1:]...)
	p.cmd.Dir = dir
	p.cmd.Stdin, p.cmd.Stdout, p.cmd.Stderr = s, s, s
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = p.cmd.Wait(); close(p.gone) }()
	go func() {
		// Something the agent left in the background may hold the terminal
		// open: the session ends with the agent, as in tmux.
		<-p.gone
		time.Sleep(200 * time.Millisecond)
		p.Close()
	}()
	return p, nil
}

func (p *unixPTY) Resize(cols, rows int) error {
	c, err := p.SyscallConn()
	if err != nil {
		return err
	}
	var e error
	err = c.Control(func(fd uintptr) {
		e = ioctl(fd, syscall.TIOCSWINSZ, unsafe.Pointer(&winsize{rows: uint16(rows), cols: uint16(cols)}))
	})
	return errors.Join(err, e)
}

func (p *unixPTY) PID() int { return p.cmd.Process.Pid }
func (p *unixPTY) Wait()    { <-p.gone }

func (p *unixPTY) Close() {
	_ = syscall.Kill(-p.PID(), syscall.SIGHUP)
	select {
	case <-p.gone:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-p.PID(), syscall.SIGKILL)
	}
	_ = p.File.Close()
}

func detached() []*syscall.SysProcAttr { return []*syscall.SysProcAttr{{Setsid: true}} }

type console struct{ old syscall.Termios }

func openConsole() (*console, error) {
	c := &console{}
	return c, ioctl(0, syscall.TCGETS, unsafe.Pointer(&c.old))
}

func (c *console) raw() {
	t := c.old
	t.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	t.Oflag &^= syscall.OPOST
	t.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cflag = t.Cflag&^(syscall.CSIZE|syscall.PARENB) | syscall.CS8
	t.Cc[syscall.VMIN], t.Cc[syscall.VTIME] = 1, 0
	_ = ioctl(0, syscall.TCSETS, unsafe.Pointer(&t))
}

func (c *console) restore() { _ = ioctl(0, syscall.TCSETS, unsafe.Pointer(&c.old)) }

func (c *console) size() (int, int) {
	var w winsize
	if ioctl(1, syscall.TIOCGWINSZ, unsafe.Pointer(&w)) != nil || w.cols == 0 {
		return cols, rows
	}
	return int(w.cols), int(w.rows)
}
