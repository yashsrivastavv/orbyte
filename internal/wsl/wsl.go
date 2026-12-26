// Package wsl holds what Orbyte knows about the Windows Subsystem for Linux:
// the Windows app runs the daemon in there, and the daemon opens Windows'
// own programs from in there. No Windows calls, so it is tested everywhere.
package wsl

import (
	"os"
	"strings"
	"unicode/utf16"
)

// Inside reports whether this process runs in WSL.
func Inside() bool {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.Contains(strings.ToLower(string(b)), "microsoft")
}

// Text decodes what wsl.exe prints: UTF-16 on older versions, UTF-8 when
// WSL_UTF8=1 is understood.
func Text(b []byte) string {
	if len(b) >= 2 && (b[1] == 0 || b[0] == 0xff && b[1] == 0xfe) {
		u := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		b = []byte(string(utf16.Decode(u)))
	}
	return strings.ReplaceAll(strings.TrimPrefix(string(b), "\ufeff"), "\r", "")
}

// Distros reads `wsl.exe --list --quiet`: the installed Linux systems, the
// default first. Docker's and Rancher's own ones are not for people.
func Distros(out []byte) []string {
	var names []string
	for _, l := range strings.Split(Text(out), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "docker-desktop") || strings.HasPrefix(l, "rancher-desktop") {
			continue
		}
		names = append(names, l)
	}
	return names
}

// The scripts below are passed to bash through wsl.exe, whose quoting is
// fragile: no double quotes and no backslashes in them.

// Find prints where orbyte is, or nothing.
const Find = `command -v orbyte || ls ~/.local/bin/orbyte 2>/dev/null || true`

// Start starts the daemon on its own, so it outlives the wsl.exe that
// started it. It runs under a login shell: that loads the tokens people
// export in ~/.bashrc.
const Start = `o=$(command -v orbyte || echo ~/.local/bin/orbyte); d=${ORBYTE_DATA_DIR:-~/.orbyte}; mkdir -p $d; setsid nohup $o start >> $d/app-daemon.log 2>&1 < /dev/null & sleep 1`

// Log prints the end of the daemon's start log.
const Log = `tail -n 6 ${ORBYTE_DATA_DIR:-~/.orbyte}/app-daemon.log 2>/dev/null || true`

// Install installs Orbyte in a console the user watches (sudo may ask for
// their Linux password, for tmux).
const Install = `curl -fsSL https://github.com/yashsrivastavv/orbyte/releases/latest/download/install.sh | ORBYTE_NO_OPEN=1 sh; if command -v orbyte >/dev/null || [ -x ~/.local/bin/orbyte ]; then echo; echo Orbyte is installed. This window closes by itself.; sleep 3; else echo; echo Orbyte was not installed. Press Enter to close.; read x; fi`

// Bash is the wsl.exe arguments that run script in distro.
func Bash(distro, script string) []string {
	return []string{"-d", distro, "-e", "bash", "-lic", script}
}
