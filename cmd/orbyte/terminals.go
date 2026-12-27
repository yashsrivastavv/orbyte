package main

import (
	"os"
	"runtime"

	"github.com/yashsrivastavv/orbyte/internal/config"
	"github.com/yashsrivastavv/orbyte/internal/runtime/ptyhost"
	"github.com/yashsrivastavv/orbyte/internal/runtime/tmux"
	"github.com/yashsrivastavv/orbyte/internal/session"
)

// ownTerminals reports whether agents run in Orbyte's own terminal host
// rather than in tmux: always on Windows, and on Linux with
// ORBYTE_RUNTIME=host, which is how the host is tested.
func ownTerminals() bool {
	return runtime.GOOS == "windows" || runtime.GOOS == "linux" && os.Getenv("ORBYTE_RUNTIME") == "host"
}

func terminals(cfg config.Config, bin string) session.Runtime {
	if ownTerminals() {
		return ptyhost.New(cfg.DataDir, bin)
	}
	return tmux.New()
}

func fileExists(p string) bool { _, err := os.Lstat(p); return err == nil }
