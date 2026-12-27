package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/domain"
	"github.com/yashsrivastavv/orbyte/internal/sys"
	"github.com/yashsrivastavv/orbyte/internal/wsl"
)

// Open an agent's worktree in a code editor (the "Open in…" menu): VS Code,
// Cursor, IntelliJ IDEA, or the file manager. Only the agent's own folder is
// ever opened. The app may have been started outside a shell (Finder, a
// desktop launcher), so PATH can be short: known install places are searched
// too, and on macOS the app bundle itself is used when there is no CLI.

type editor struct {
	ID, Label string
	CLIs      []string // command names, first found wins
	MacApps   []string // app bundle names in /Applications or ~/Applications
	// LinuxGlobs are launchers outside PATH (JetBrains Toolbox apps,
	// unpacked tarballs), ~ for the home folder; the newest match wins.
	LinuxGlobs []string
	// WinGlobs are the programs on Windows, with %NAME% for folders.
	WinGlobs []string
}

// The menu shows them in this order, the last one used first.
var editors = []editor{
	{ID: "files", Label: fileManagerLabel()},
	{ID: "terminal", Label: "Terminal"},
	{ID: "vscode", Label: "VS Code", CLIs: []string{"code", "code-insiders", "codium"},
		MacApps:  []string{"Visual Studio Code", "Visual Studio Code - Insiders", "VSCodium"},
		WinGlobs: []string{`%LOCALAPPDATA%\Programs\Microsoft VS Code\Code.exe`, `%ProgramFiles%\Microsoft VS Code\Code.exe`}},
	{ID: "cursor", Label: "Cursor", CLIs: []string{"cursor"}, MacApps: []string{"Cursor"},
		WinGlobs: []string{`%LOCALAPPDATA%\Programs\cursor\Cursor.exe`}},
	{ID: "intellij", Label: "IntelliJ IDEA", CLIs: []string{"idea", "intellij-idea-ultimate", "intellij-idea-community", "idea.sh"},
		MacApps: []string{"IntelliJ IDEA", "IntelliJ IDEA Ultimate", "IntelliJ IDEA CE", "IntelliJ IDEA Community Edition"},
		// Toolbox 2 makes no shell scripts unless asked; JetBrains' tarball
		// unpacks to idea-IU-<build> or idea-IC-<build>, usually in /opt or ~.
		LinuxGlobs: []string{"~/.local/share/JetBrains/Toolbox/apps/intellij-idea*/bin/idea", "~/.local/share/JetBrains/Toolbox/apps/intellij-idea*/bin/idea.sh",
			"~/.local/share/JetBrains/Toolbox/apps/IDEA-*/*/*/bin/idea.sh", "~/.local/share/JetBrains/Toolbox/apps/idea*/bin/idea.sh",
			"/opt/idea*/bin/idea", "/opt/idea*/bin/idea.sh", "/opt/intellij*/bin/idea.sh", "/opt/jetbrains/idea*/bin/idea.sh",
			"/usr/local/idea*/bin/idea.sh", "/usr/share/idea*/bin/idea.sh", "~/idea*/bin/idea.sh", "~/Applications/idea*/bin/idea.sh",
			"~/.local/share/flatpak/exports/bin/com.jetbrains.IntelliJ-IDEA-*", "/var/lib/flatpak/exports/bin/com.jetbrains.IntelliJ-IDEA-*"},
		WinGlobs: []string{`%LOCALAPPDATA%\Programs\IntelliJ IDEA*\bin\idea64.exe`, `%ProgramFiles%\JetBrains\IntelliJ IDEA*\bin\idea64.exe`}},
	{ID: "antigravity", Label: "Antigravity", CLIs: []string{"antigravity"}, MacApps: []string{"Antigravity"},
		WinGlobs: []string{`%LOCALAPPDATA%\Programs\Antigravity\Antigravity.exe`}},
	{ID: "windsurf", Label: "Windsurf", CLIs: []string{"windsurf"}, MacApps: []string{"Windsurf"},
		WinGlobs: []string{`%LOCALAPPDATA%\Programs\Windsurf\Windsurf.exe`}},
	{ID: "zed", Label: "Zed", CLIs: []string{"zed", "zeditor"}, MacApps: []string{"Zed"},
		WinGlobs: []string{`%LOCALAPPDATA%\Programs\Zed\Zed.exe`}},
}

// linuxTerminals are terminal emulators and how each is told its starting
// folder; the first one installed wins.
var linuxTerminals = []struct {
	cli  string
	args func(dir string) []string
}{
	{"gnome-terminal", func(d string) []string { return []string{"--working-directory=" + d} }},
	{"ptyxis", func(d string) []string { return []string{"--new-window", "--working-directory=" + d} }},
	{"kgx", func(d string) []string { return []string{"--working-directory=" + d} }},
	{"konsole", func(d string) []string { return []string{"--workdir", d} }},
	{"xfce4-terminal", func(d string) []string { return []string{"--working-directory=" + d} }},
	{"tilix", func(d string) []string { return []string{"-w", d} }},
	{"kitty", func(d string) []string { return []string{"--directory", d} }},
	{"alacritty", func(d string) []string { return []string{"--working-directory", d} }},
	{"wezterm", func(d string) []string { return []string{"start", "--cwd", d} }},
	{"foot", func(d string) []string { return []string{"--working-directory=" + d} }},
	{"x-terminal-emulator", func(string) []string { return nil }}, // starts in cmd.Dir
	{"xterm", func(string) []string { return nil }},
}

func fileManagerLabel() string {
	switch runtime.GOOS {
	case "darwin":
		return "Finder"
	case "windows":
		return "File Explorer"
	}
	return "Files"
}

// extraBinDirs are where editors put their command when PATH may not say so.
func extraBinDirs() []string {
	home, _ := os.UserHomeDir()
	dirs := []string{"/usr/local/bin", "/opt/homebrew/bin", "/usr/bin", "/snap/bin", "/var/lib/flatpak/exports/bin", filepath.Join(home, ".local/share/flatpak/exports/bin"),
		filepath.Join(home, ".local/bin"),
		filepath.Join(home, ".local/share/JetBrains/Toolbox/scripts"),
		filepath.Join(home, "Library/Application Support/JetBrains/Toolbox/scripts"),
		"/usr/share/code/bin", "/opt/cursor"}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/Applications/Visual Studio Code.app/Contents/Resources/app/bin",
			"/Applications/Cursor.app/Contents/Resources/app/bin")
	}
	return dirs
}

func findCLI(names []string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	for _, d := range extraBinDirs() {
		for _, n := range names {
			p := filepath.Join(d, n)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && (fi.Mode()&0o111 != 0 || runtime.GOOS == "windows") {
				return p
			}
		}
	}
	return ""
}

// findWindowsApp is the newest program that matches, or "".
func findWindowsApp(globs []string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	for _, g := range globs {
		for _, v := range []string{"LOCALAPPDATA", "ProgramFiles"} {
			g = strings.ReplaceAll(g, "%"+v+"%", os.Getenv(v))
		}
		if m, _ := filepath.Glob(g); len(m) > 0 {
			return m[len(m)-1]
		}
	}
	return ""
}

func findMacApp(names []string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	home, _ := os.UserHomeDir()
	for _, n := range names {
		for _, d := range []string{"/Applications", filepath.Join(home, "Applications"), filepath.Join(home, "Applications/JetBrains Toolbox")} {
			p := filepath.Join(d, n+".app")
			if fi, err := os.Stat(p); err == nil && fi.IsDir() {
				return p
			}
		}
	}
	return ""
}

// command returns how to open dir with e, or nil when e is not installed.
func (e editor) command(dir string) *exec.Cmd {
	if e.ID == "terminal" {
		if runtime.GOOS == "darwin" {
			if app := findMacApp([]string{"iTerm"}); app != "" {
				return exec.Command("open", "-a", app, dir)
			}
			return exec.Command("open", "-a", "Terminal", dir)
		}
		if runtime.GOOS == "windows" {
			if p := findCLI([]string{"wt.exe"}); p != "" {
				return exec.Command(p, "-d", strings.ReplaceAll(dir, ";", `\;`))
			}
			return exec.Command("conhost.exe", "powershell.exe") // starts in cmd.Dir
		}
		if wsl.Inside() {
			// Windows Terminal, in the same Linux system. It splits its
			// arguments at semicolons.
			if p := findCLI([]string{"wt.exe"}); p != "" {
				return exec.Command(p, "wsl.exe", "-d", os.Getenv("WSL_DISTRO_NAME"), "--cd", strings.ReplaceAll(dir, ";", `\;`))
			}
		}
		for _, t := range linuxTerminals {
			if p := findCLI([]string{t.cli}); p != "" {
				return exec.Command(p, t.args(dir)...)
			}
		}
		return nil
	}
	if e.ID == "files" {
		switch runtime.GOOS {
		case "darwin":
			return exec.Command("open", dir)
		case "windows":
			return exec.Command("explorer.exe", dir)
		case "linux":
			if wsl.Inside() {
				if p := findCLI([]string{"explorer.exe"}); p != "" {
					return exec.Command(p, ".") // the caller starts it in dir
				}
			}
			if p := findCLI([]string{"xdg-open"}); p != "" {
				return exec.Command(p, dir)
			}
		}
		return nil
	}
	if app := findMacApp(e.MacApps); app != "" {
		// open -a works with or without the editor's shell command installed.
		return exec.Command("open", "-na", app, "--args", dir)
	}
	if p := findWindowsApp(e.WinGlobs); p != "" {
		return exec.Command(p, dir)
	}
	if p := findCLI(e.CLIs); p != "" {
		return exec.Command(p, dir)
	}
	if runtime.GOOS == "linux" {
		if p := findGlob(e.LinuxGlobs); p != "" {
			return exec.Command(p, dir)
		}
		// Last, the launcher its menu entry runs, wherever it was installed.
		if argv := desktopExec(linuxDesktopIDs[e.ID]); argv != nil {
			return exec.Command(argv[0], append(argv[1:], dir)...)
		}
	}
	return nil
}

// findGlob is the newest executable matching any of the patterns.
func findGlob(globs []string) string {
	home, _ := os.UserHomeDir()
	best, bestAt := "", time.Time{}
	for _, g := range globs {
		if strings.HasPrefix(g, "~/") {
			g = filepath.Join(home, g[2:])
		}
		ms, _ := filepath.Glob(g)
		for _, m := range ms {
			fi, err := os.Stat(m)
			if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
				continue
			}
			if best == "" || fi.ModTime().After(bestAt) {
				best, bestAt = m, fi.ModTime()
			}
		}
		if best != "" {
			return best // patterns are in order of preference
		}
	}
	return ""
}

// desktopExec is the command of the first of these .desktop entries whose
// program exists, without its %f/%U field codes.
func desktopExec(ids []string) []string {
	for _, id := range ids {
		for _, d := range xdgDataDirs() {
			files, _ := filepath.Glob(filepath.Join(d, "applications", id+".desktop"))
			for _, f := range files {
				argv := splitExec(readDesktopKey(f, "Exec"))
				if len(argv) == 0 {
					continue
				}
				prog := argv[0]
				if !filepath.IsAbs(prog) {
					if prog = findCLI([]string{prog}); prog == "" {
						continue
					}
				} else if fi, err := os.Stat(prog); err != nil || fi.IsDir() {
					continue
				}
				argv[0] = prog
				return argv
			}
		}
	}
	return nil
}

// splitExec splits a desktop Exec line into words, honouring double quotes
// and dropping field codes such as %f and %U.
func splitExec(line string) []string {
	var out []string
	var cur strings.Builder
	in, had := false, false
	for _, r := range line {
		switch {
		case r == '"':
			in, had = !in, true
		case (r == ' ' || r == '\t') && !in:
			if had || cur.Len() > 0 {
				out = append(out, cur.String())
			}
			cur.Reset()
			had = false
		default:
			cur.WriteRune(r)
		}
	}
	if had || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	words := out[:0]
	for _, w := range out {
		if len(w) == 2 && w[0] == '%' {
			continue
		}
		words = append(words, w)
	}
	return words
}

// EditorInfo is one editor found on this computer.
type EditorInfo struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon,omitempty"` // the app's own icon, when found on this computer
}

func (s *Server) installedEditors() []EditorInfo {
	var out []EditorInfo
	for _, e := range editors {
		if e.command(os.TempDir()) != nil {
			info := EditorInfo{ID: e.ID, Label: e.Label}
			if s.icons.file(e, s.editorIconDir()) != "" {
				info.Icon = "/api/v1/editors/" + e.ID + "/icon"
			}
			out = append(out, info)
		}
	}
	return out
}

func (s *Server) editorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/editors", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.installedEditors())
	})
	mux.HandleFunc("GET /api/v1/editors/{id}/icon", s.serveEditorIcon)
	mux.HandleFunc("POST /api/v1/sessions/{ref}/open", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Editor string `json:"editor"`
		}
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		var e *editor
		for i := range editors {
			if editors[i].ID == strings.ToLower(strings.TrimSpace(req.Editor)) {
				e = &editors[i]
			}
		}
		if e == nil {
			writeErr(w, fmt.Errorf("unknown editor %q", req.Editor))
			return
		}
		sess, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		if sess.Role == domain.RoleCore {
			writeErr(w, errors.New("Core has no code folder to open"))
			return
		}
		if sess.Worktree == "" {
			writeErr(w, fmt.Errorf("%s has no folder", sess.Name))
			return
		}
		if fi, err := os.Stat(sess.Worktree); err != nil || !fi.IsDir() {
			writeErr(w, fmt.Errorf("%s's folder is gone: %s", sess.Name, sess.Worktree))
			return
		}
		cmd := e.command(sess.Worktree)
		if cmd == nil {
			writeErr(w, fmt.Errorf("%s is not installed on this computer", e.Label))
			return
		}
		cmd.Dir = sess.Worktree
		cmd.SysProcAttr = sys.Detached() // keeps running if Orbyte restarts
		if err := cmd.Start(); err != nil {
			writeErr(w, errors.New("could not open "+e.Label+": "+err.Error()))
			return
		}
		go cmd.Wait() // reap it; the editor itself keeps running
		writeJSON(w, 200, map[string]string{"opened": sess.Worktree, "editor": e.Label})
	})
}
