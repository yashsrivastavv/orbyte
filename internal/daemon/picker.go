package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/wsl"
)

// The page cannot see your disk: a browser only hands it a file's contents,
// never its path. So the daemon, which runs on your computer, opens the
// system's own chooser and returns the path you picked.

// pickFolder opens the desktop's folder chooser and returns the folder, or
// "" when you cancel.
func pickFolder(ctx context.Context, title, start string) (string, error) {
	if start == "" {
		start, _ = os.UserHomeDir()
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		script := `POSIX path of (choose folder with prompt ` + appleString(title) + ` default location (POSIX file ` + appleString(start) + `))`
		cmd = exec.CommandContext(ctx, "osascript", "-e", script)
	case "windows":
		p, err := windowsChooser(ctx, title, start)
		if err != nil || p == "" {
			return "", err
		}
		return filepath.Clean(p), nil
	case "linux":
		switch {
		case wsl.Inside() && have("powershell.exe"):
			return pickFolderWindows(ctx, title, start)
		case have("zenity"):
			cmd = exec.CommandContext(ctx, "zenity", "--file-selection", "--directory", "--title="+title, "--filename="+strings.TrimRight(start, "/")+"/")
		case have("kdialog"):
			cmd = exec.CommandContext(ctx, "kdialog", "--getexistingdirectory", start, "--title", title)
		case have("python3"):
			cmd = exec.CommandContext(ctx, "python3", "-c", gtkChooser, title, start)
		default:
			return "", errors.New("no folder chooser on this computer: install zenity (sudo apt install zenity), or type the path")
		}
	default:
		return "", errors.New("choosing a folder is not supported here: type the path")
	}
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(strings.TrimSpace(string(out))) == 0 {
		return "", nil // cancelled
	}
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", nil
	}
	p = filepath.Clean(p)
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return "", errors.New("that is not a folder: " + p)
	}
	return p, nil
}

// pickFolderWindows opens Windows' folder chooser from inside WSL and turns
// the answer into a Linux path.
func pickFolderWindows(ctx context.Context, title, start string) (string, error) {
	win, _ := exec.CommandContext(ctx, "wslpath", "-w", start).Output()
	picked, err := windowsChooser(ctx, title, string(win))
	if err != nil || picked == "" {
		return "", err
	}
	p, err := exec.CommandContext(ctx, "wslpath", "-u", picked).Output()
	if err != nil {
		return "", errors.New("WSL cannot see that folder: " + picked)
	}
	return filepath.Clean(strings.TrimSpace(string(p))), nil
}

// windowsChooser is Windows' own folder chooser: a Windows path, or "" when
// you cancel.
func windowsChooser(ctx context.Context, title, start string) (string, error) {
	quote := func(s string) string { return "'" + strings.ReplaceAll(strings.TrimSpace(s), "'", "''") + "'" }
	script := "[Console]::OutputEncoding=[Text.Encoding]::UTF8;Add-Type -AssemblyName System.Windows.Forms;" +
		"$d=New-Object System.Windows.Forms.FolderBrowserDialog;$d.Description=" + quote(title) + ";$d.SelectedPath=" + quote(start) + ";" +
		"$f=New-Object System.Windows.Forms.Form;$f.TopMost=$true;if($d.ShowDialog($f) -eq 'OK'){[Console]::Write($d.SelectedPath)}"
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-STA", "-Command", script).Output()
	if err != nil {
		return "", errors.New("Windows' folder chooser did not open: type the path")
	}
	return strings.TrimSpace(string(out)), nil
}

func have(bin string) bool { _, err := exec.LookPath(bin); return err == nil }

func appleString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// gtkChooser is the GTK folder chooser, for desktops without zenity.
const gtkChooser = `
import sys
import gi
gi.require_version("Gtk", "3.0")
from gi.repository import Gtk
d = Gtk.FileChooserNative.new(sys.argv[1], None, Gtk.FileChooserAction.SELECT_FOLDER, "Choose", "Cancel")
d.set_current_folder(sys.argv[2])
if d.run() == Gtk.ResponseType.ACCEPT:
    print(d.get_filename())
`

func (s *Server) pickerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/pick-folder", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Title, Start string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if req.Title == "" {
			req.Title = "Choose a folder"
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
		defer cancel()
		p, err := pickFolder(ctx, req.Title, req.Start)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"path": p, "cancelled": p == ""})
	})
	// A picture you pasted as a file (copied in the file manager): the page
	// only gets its path, so the daemon reads it from disk.
	mux.HandleFunc("POST /api/v1/sessions/{ref}/images/from-path", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		x, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		raw, code, err := readPictureFile(req.Path)
		if err != nil {
			writeJSON(w, code, errorBody{Error: err.Error()})
			return
		}
		saved, name, err := s.saveImage(r.Context(), x, raw)
		if err != nil {
			writeJSON(w, 400, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 200, map[string]string{"path": saved, "name": name})
	})
}
