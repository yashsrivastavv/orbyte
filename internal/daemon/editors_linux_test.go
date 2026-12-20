package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestIntelliJFoundOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local/share"))
	t.Setenv("XDG_DATA_DIRS", t.TempDir())
	var idea editor
	for _, e := range editors {
		if e.ID == "intellij" {
			idea = e
		}
	}
	if idea.command("/w") != nil {
		t.Skip("this computer has IntelliJ installed")
	}

	// From its menu entry, wherever it lives.
	bin := filepath.Join(home, "apps/my idea/bin/idea")
	os.MkdirAll(filepath.Dir(bin), 0o755)
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	apps := filepath.Join(home, ".local/share/applications")
	os.MkdirAll(apps, 0o755)
	os.WriteFile(filepath.Join(apps, "jetbrains-idea-2f1a.desktop"), []byte("[Desktop Entry]\nName=IntelliJ IDEA\nExec=\""+bin+"\" %u\nIcon=idea\n"), 0o644)
	if c := idea.command("/w"); c == nil || !reflect.DeepEqual(c.Args, []string{bin, "/w"}) {
		t.Fatalf("from the menu entry: %v", c)
	}

	// From JetBrains Toolbox 2, which makes no shell script.
	tb := filepath.Join(home, ".local/share/JetBrains/Toolbox/apps/intellij-idea-ultimate/bin/idea")
	os.MkdirAll(filepath.Dir(tb), 0o755)
	os.WriteFile(tb, []byte("#!/bin/sh\n"), 0o755)
	if c := idea.command("/w"); c == nil || c.Args[0] != tb {
		t.Fatalf("from Toolbox: %v", c)
	}
}

func TestSplitExec(t *testing.T) {
	got := splitExec(`/usr/bin/flatpak run --branch=stable "com.jetbrains.IntelliJ-IDEA-Community" %U`)
	want := []string{"/usr/bin/flatpak", "run", "--branch=stable", "com.jetbrains.IntelliJ-IDEA-Community"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}
