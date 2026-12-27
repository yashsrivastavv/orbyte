//go:build !linux && !windows

package ptyhost

import (
	"errors"
	"syscall"
)

var errHere = errors.New("Orbyte uses tmux on this system")

func resolve(argv []string) ([]string, error)            { return argv, errHere }
func start([]string, string, int, int) (terminal, error) { return nil, errHere }
func detached() []*syscall.SysProcAttr                   { return []*syscall.SysProcAttr{{Setsid: true}} }

type console struct{}

func openConsole() (*console, error) { return nil, errHere }
func (c *console) raw()              {}
func (c *console) restore()          {}
func (c *console) size() (int, int)  { return cols, rows }
