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
	"syscall"

	"github.com/yashsrivastavv/orbyte/internal/domain"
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
}

// The menu shows them in this order, the last one used first.
var editors = []editor{
	{ID: "files", Label: fileManagerLabel()},
	{ID: "terminal", Label: "Terminal"},
	{ID: "vscode", Label: "VS Code", CLIs: []string{"code", "code-insiders", "codium"},
		MacApps: []string{"Visual Studio Code", "Visual Studio Code - Insiders", "VSCodium"}},
	{ID: "cursor", Label: "Cursor", CLIs: []string{"cursor"}, MacApps: []string{"Cursor"}},
	{ID: "intellij", Label: "IntelliJ IDEA", CLIs: []string{"idea", "intellij-idea-ultimate", "intellij-idea-community", "idea.sh"},
		MacApps: []string{"IntelliJ IDEA", "IntelliJ IDEA Ultimate", "IntelliJ IDEA CE", "IntelliJ IDEA Community Edition"}},
	{ID: "antigravity", Label: "Antigravity", CLIs: []string{"antigravity"}, MacApps: []string{"Antigravity"}},
	{ID: "windsurf", Label: "Windsurf", CLIs: []string{"windsurf"}, MacApps: []string{"Windsurf"}},
	{ID: "zed", Label: "Zed", CLIs: []string{"zed", "zeditor"}, MacApps: []string{"Zed"}},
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
	if runtime.GOOS == "darwin" {
		return "Finder"
	}
	return "Files"
}

// extraBinDirs are where editors put their command when PATH may not say so.
func extraBinDirs() []string {
	home, _ := os.UserHomeDir()
	dirs := []string{"/usr/local/bin", "/opt/homebrew/bin", "/usr/bin", "/snap/bin", "/var/lib/flatpak/exports/bin",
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
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
				return p
			}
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
		case "linux":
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
	if p := findCLI(e.CLIs); p != "" {
		return exec.Command(p, dir)
	}
	return nil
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
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // keeps running if Orbyte restarts
		if err := cmd.Start(); err != nil {
			writeErr(w, errors.New("could not open "+e.Label+": "+err.Error()))
			return
		}
		go cmd.Wait() // reap it; the editor itself keeps running
		writeJSON(w, 200, map[string]string{"opened": sess.Worktree, "editor": e.Label})
	})
}
