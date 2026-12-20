package daemon

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// The Open in menu shows each app's own icon, taken from the copy installed
// on this computer: on macOS the app bundle's icon (converted to PNG with
// sips), on Linux the icon its .desktop entry names, from the icon theme.
// Nothing is bundled with Orbyte; an app whose icon can't be found keeps
// the plain icon.

// linuxDesktopIDs are the .desktop names each app installs, in the order to
// try (a trailing * matches a prefix, for JetBrains Toolbox's entries).
var linuxDesktopIDs = map[string][]string{
	"files":       {"org.gnome.Nautilus", "nautilus", "org.kde.dolphin", "thunar", "nemo", "pcmanfm", "caja"},
	"vscode":      {"code", "code_code", "com.visualstudio.code", "code-insiders", "codium", "com.vscodium.codium"},
	"cursor":      {"cursor", "cursor-url-handler"},
	"intellij":    {"jetbrains-idea", "jetbrains-idea-ce", "intellij-idea-ultimate_intellij-idea-ultimate", "intellij-idea-community_intellij-idea-community", "jetbrains-idea*", "com.jetbrains.IntelliJ-IDEA-Ultimate", "com.jetbrains.IntelliJ-IDEA-Community", "intellij-idea*", "idea*"},
	"antigravity": {"antigravity", "google-antigravity"},
	"windsurf":    {"windsurf"},
	"zed":         {"dev.zed.Zed", "zed"},
}

// terminalDesktopIDs: the .desktop names of each terminal, by command.
var terminalDesktopIDs = map[string][]string{
	"gnome-terminal": {"org.gnome.Terminal"}, "ptyxis": {"org.gnome.Ptyxis"}, "kgx": {"org.gnome.Console"},
	"konsole": {"org.kde.konsole"}, "xfce4-terminal": {"xfce4-terminal"}, "tilix": {"com.gexperts.Tilix"},
	"kitty": {"kitty"}, "alacritty": {"Alacritty", "alacritty"}, "wezterm": {"org.wezfurlong.wezterm"},
	"foot": {"foot", "org.codeberg.dnkl.foot"}, "xterm": {"xterm", "debian-xterm"},
}

func xdgDataDirs() []string {
	home, _ := os.UserHomeDir()
	user := os.Getenv("XDG_DATA_HOME")
	if user == "" {
		user = filepath.Join(home, ".local/share")
	}
	sys := os.Getenv("XDG_DATA_DIRS")
	if sys == "" {
		sys = "/usr/local/share:/usr/share"
	}
	dirs := []string{user}
	for _, d := range strings.Split(sys, ":") {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	return append(dirs, "/var/lib/snapd/desktop", "/var/lib/flatpak/exports/share", filepath.Join(home, ".local/share/flatpak/exports/share"))
}

// desktopIcon reads Icon= from the first of the given .desktop entries found.
func desktopIcon(ids []string) string {
	for _, id := range ids {
		for _, d := range xdgDataDirs() {
			var files []string
			if strings.HasSuffix(id, "*") {
				files, _ = filepath.Glob(filepath.Join(d, "applications", id+".desktop"))
			} else {
				files = []string{filepath.Join(d, "applications", id+".desktop")}
			}
			for _, f := range files {
				if icon := readDesktopKey(f, "Icon"); icon != "" {
					return icon
				}
			}
		}
	}
	return ""
}

func readDesktopKey(file, key string) string {
	fh, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	inEntry := false
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[") {
			inEntry = l == "[Desktop Entry]"
			continue
		}
		if inEntry && strings.HasPrefix(l, key+"=") {
			return strings.TrimSpace(strings.TrimPrefix(l, key+"="))
		}
	}
	return ""
}

// themeIcon finds a named icon in the hicolor theme or pixmaps.
func themeIcon(name string) string {
	if filepath.IsAbs(name) {
		if fi, err := os.Stat(name); err == nil && fi.Mode().IsRegular() {
			return name
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	bases := []string{filepath.Join(home, ".icons")}
	for _, d := range xdgDataDirs() {
		bases = append(bases, filepath.Join(d, "icons"))
	}
	sizes := []string{"scalable", "256x256", "128x128", "512x512", "96x96", "64x64", "48x48", "32x32"}
	for _, b := range bases {
		for _, sz := range sizes {
			for _, ext := range []string{".svg", ".png"} {
				p := filepath.Join(b, "hicolor", sz, "apps", name+ext)
				if _, err := os.Stat(p); err == nil {
					return p
				}
			}
		}
	}
	for _, d := range append([]string{"/usr/share/pixmaps"}, filepath.Join(xdgDataDirs()[0], "pixmaps")) {
		for _, ext := range []string{".svg", ".png"} {
			p := filepath.Join(d, name+ext)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

// macAppPath is the app bundle the editor opens with on macOS.
func (e editor) macAppPath() string {
	switch e.ID {
	case "files":
		return "/System/Library/CoreServices/Finder.app"
	case "terminal":
		if app := findMacApp([]string{"iTerm"}); app != "" {
			return app
		}
		for _, p := range []string{"/System/Applications/Utilities/Terminal.app", "/Applications/Utilities/Terminal.app"} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		return ""
	}
	return findMacApp(e.MacApps)
}

// macIcns finds the .icns file of an app bundle.
func macIcns(app string) string {
	res := filepath.Join(app, "Contents", "Resources")
	if out, err := exec.Command("plutil", "-extract", "CFBundleIconFile", "raw", "-o", "-", filepath.Join(app, "Contents", "Info.plist")).Output(); err == nil {
		name := strings.TrimSpace(string(out))
		if name != "" {
			if !strings.HasSuffix(name, ".icns") {
				name += ".icns"
			}
			if _, err := os.Stat(filepath.Join(res, name)); err == nil {
				return filepath.Join(res, name)
			}
		}
	}
	if m, _ := filepath.Glob(filepath.Join(res, "*.icns")); len(m) > 0 {
		return m[0]
	}
	return ""
}

// iconSource is where the editor's own icon is on this computer.
func (e editor) iconSource() string {
	if runtime.GOOS == "darwin" {
		if app := e.macAppPath(); app != "" {
			return macIcns(app)
		}
		return ""
	}
	ids := linuxDesktopIDs[e.ID]
	if e.ID == "terminal" {
		for _, t := range linuxTerminals {
			if findCLI([]string{t.cli}) != "" {
				ids = terminalDesktopIDs[t.cli]
				break
			}
		}
	}
	if name := desktopIcon(ids); name != "" {
		return themeIcon(name)
	}
	return ""
}

type editorIcons struct {
	mu   sync.Mutex
	done map[string]string // editor ID -> servable file ("" = none)
}

// file gives the servable icon for an editor, converting a macOS .icns to
// PNG once, under dir.
func (c *editorIcons) file(e editor, dir string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done == nil {
		c.done = map[string]string{}
	}
	if f, ok := c.done[e.ID]; ok {
		return f
	}
	src := e.iconSource()
	out := src
	if strings.HasSuffix(src, ".icns") {
		out = ""
		sum := sha1.Sum([]byte(src))
		png := filepath.Join(dir, e.ID+"-"+hex.EncodeToString(sum[:6])+".png")
		if _, err := os.Stat(png); err == nil {
			out = png
		} else if os.MkdirAll(dir, 0o700) == nil &&
			exec.Command("sips", "-s", "format", "png", "-Z", "64", src, "--out", png).Run() == nil {
			out = png
		}
	}
	c.done[e.ID] = out
	return out
}

func (s *Server) editorIconDir() string {
	if s.DataDir != "" {
		return filepath.Join(s.DataDir, "cache", "icons")
	}
	return filepath.Join(os.TempDir(), "orbyte-icons")
}

func (s *Server) serveEditorIcon(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	for _, e := range editors {
		if e.ID != id {
			continue
		}
		f := s.icons.file(e, s.editorIconDir())
		fi, err := os.Stat(f)
		if f == "" || err != nil || fi.Size() > 2<<20 {
			http.NotFound(w, r)
			return
		}
		ct := "image/png"
		if strings.HasSuffix(f, ".svg") {
			ct = "image/svg+xml"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeFile(w, r, f)
		return
	}
	http.NotFound(w, r)
}
