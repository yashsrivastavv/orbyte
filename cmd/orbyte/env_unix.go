//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/sys"
)

// shellEnv is the environment your interactive login shell sets up (what
// ~/.profile and ~/.bashrc or ~/.zshrc export), starting from base.
func shellEnv(base []string) ([]string, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	const mark = "\x00ORBYTE-ENV\x00"
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-lic", `printf '\0ORBYTE-ENV\0'; env -0`)
	cmd.Env = base
	cmd.Stdin = nil
	cmd.SysProcAttr = sys.Detached() // no terminal: an interactive shell must not take one
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil, err
	}
	i := strings.LastIndex(string(out), mark)
	if i < 0 {
		return nil, errors.New("no environment in the shell's output")
	}
	var env []string
	for _, kv := range strings.Split(string(out[i+len(mark):]), "\x00") {
		if k, _, ok := strings.Cut(kv, "="); ok && k != "" && k != "_" && k != "SHLVL" && k != "PWD" && k != "OLDPWD" {
			env = append(env, kv)
		}
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			return env, nil
		}
	}
	return nil, errors.New("the shell's environment has no PATH")
}
