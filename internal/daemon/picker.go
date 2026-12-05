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
	case "linux":
		switch {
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
		p := strings.TrimPrefix(strings.TrimSpace(req.Path), "file://")
		if !filepath.IsAbs(p) {
			writeJSON(w, 400, errorBody{Error: "not a file on this computer"})
			return
		}
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			writeJSON(w, 400, errorBody{Error: "can't read " + p})
			return
		}
		if fi.Size() > maxImage {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorBody{Error: "the picture is too large (10 MB at most)"})
			return
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			writeErr(w, err)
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
