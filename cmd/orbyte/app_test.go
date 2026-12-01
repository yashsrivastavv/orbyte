package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDesktopEntry(t *testing.T) {
	e := desktopEntry("/home/yash/My Tools/orbyte")
	if !strings.Contains(e, `Exec="/home/yash/My Tools/orbyte" app`) || !strings.Contains(e, "StartupWMClass=Orbyte") {
		t.Fatalf("entry:\n%s", e)
	}
	if got := desktopExecQuote(`/opt/a$b"c`); got != `"/opt/a\$b\"c"` {
		t.Fatalf("quote %s", got)
	}
	if got := desktopExecQuote("/usr/local/bin/orbyte"); got != "/usr/local/bin/orbyte" {
		t.Fatalf("plain path quoted: %s", got)
	}
}

func TestDropStaleLauncherKeepsOthersFiles(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	if _, err := os.Stat(systemLauncher); err != nil {
		t.Skip("no package launcher on this machine")
	}
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	entry := filepath.Join(dir, "applications", "orbyte.desktop")
	os.MkdirAll(filepath.Dir(entry), 0o755)
	os.WriteFile(entry, []byte("[Desktop Entry]\nName=Something else\n"), 0o644)
	dropStaleLauncher()
	if _, err := os.Stat(entry); err != nil {
		t.Fatal("removed a file Orbyte did not write")
	}
	os.WriteFile(entry, []byte(desktopEntry("/old/orbyte")), 0o644)
	dropStaleLauncher()
	if _, err := os.Stat(entry); err == nil {
		t.Fatal("stale Orbyte launcher kept")
	}
}
