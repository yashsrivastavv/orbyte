package wsl

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestDistros(t *testing.T) {
	var b []byte
	for _, u := range utf16.Encode([]rune("Ubuntu\r\ndocker-desktop\r\nDebian GNU\r\n")) {
		b = append(b, byte(u), byte(u>>8))
	}
	for _, in := range [][]byte{b, []byte("Ubuntu\ndocker-desktop-data\nDebian GNU\n")} {
		if got := Distros(in); !reflect.DeepEqual(got, []string{"Ubuntu", "Debian GNU"}) {
			t.Fatalf("%q", got)
		}
	}
	if got := Distros(nil); got != nil {
		t.Fatalf("%q", got)
	}
}

func TestScriptsSurviveWSLQuoting(t *testing.T) {
	for _, s := range []string{Find, Start, Log, Install} {
		if strings.ContainsAny(s, "\"\\\n") {
			t.Errorf("quotes, backslashes or newlines in %q", s)
		}
	}
}

// Start leaves the daemon running after the shell that started it is gone.
func TestStart(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("needs setsid")
	}
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "orbyte"), []byte("#!/bin/sh\necho started $1; sleep 2; echo alive\n"), 0o755)
	run := func(script string) string {
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run(Find); got != filepath.Join(bin, "orbyte") {
		t.Fatalf("Find: %q", got)
	}
	run(Start)
	for i := 0; i < 30 && !strings.Contains(run(Log), "alive"); i++ {
		time.Sleep(200 * time.Millisecond)
	}
	if got := run(Log); got != "started start\nalive" {
		t.Fatalf("Log: %q", got)
	}
}
