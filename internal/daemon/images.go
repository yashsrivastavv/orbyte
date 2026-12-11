package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/yashsrivastavv/orbyte/internal/domain"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/session"
	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// Pictures you attach to a message are saved in the agent's own folder
// (.orbyte/images, kept out of git) and their paths go in the message:
// Claude Code reads an image from a path the way it does a dragged-in file,
// and the folder is one it may read without asking.
const imageDir = session.ImageDir

// maxImage bounds one picture (10 MB once decoded).
const maxImage = 10 << 20

var imageName = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{6}\.(png|jpg|gif|webp)$`)

// imageKind tells a picture's type from its first bytes, never from its name.
func imageKind(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		return "jpg"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "gif"
	case len(b) > 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "webp"
	}
	return ""
}

func (s *Server) imageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/sessions/{ref}/images", func(w http.ResponseWriter, r *http.Request) {
		x, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		var req struct{ Data string } // base64, or a data: URL
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxImage*4/3+4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorBody{Error: "the picture is too large (10 MB at most)"})
			return
		}
		data := req.Data
		if i := strings.Index(data, ","); strings.HasPrefix(data, "data:") && i > 0 {
			data = data[i+1:]
		}
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(raw) == 0 {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: "that is not a picture"})
			return
		}
		path, name, err := s.saveImage(r.Context(), x, raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 200, map[string]string{"path": path, "name": name})
	})
	// The pictures sent to an agent, for its conversation view.
	mux.HandleFunc("GET /api/v1/sessions/{ref}/images/{name}", func(w http.ResponseWriter, r *http.Request) {
		x, err := s.Sessions.Resolve(r.Context(), r.PathValue("ref"))
		if err != nil {
			writeErr(w, err)
			return
		}
		name := r.PathValue("name")
		if x.Worktree == "" || !imageName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeFile(w, r, filepath.Join(x.Worktree, imageDir, name))
	})
}

// saveImage keeps a picture in the agent's own folder (.orbyte/images, out
// of git) and returns where.
func (s *Server) saveImage(ctx context.Context, x domain.Session, raw []byte) (string, string, error) {
	if x.Worktree == "" || x.Terminated {
		return "", "", errors.New(x.Name + " has no folder to put the picture in")
	}
	kind := imageKind(raw)
	if kind == "" {
		return "", "", errors.New("attach a PNG, JPEG, GIF or WebP picture")
	}
	dir := filepath.Join(x.Worktree, imageDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	_ = workspace.Exclude(ctx, x.Worktree, ".orbyte/")
	var rnd [3]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("%s-%s.%s", time.Now().Format("20060102-150405"), hex.EncodeToString(rnd[:]), kind)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", "", err
	}
	return path, name, nil
}

// Pictures attached before there is an agent to hold them (the notes of
// Plan with Core) wait in <data>/drafts/images; the agent gets a copy in its
// own folder when it starts. A week later they are removed.
func (s *Server) draftImageDir() string {
	return filepath.Join(filepath.Dir(s.Sessions.Worktrees.Root), "drafts", "images")
}

// DraftImages turns picture names from the page into their paths.
func (s *Server) DraftImages(names []string) ([]string, error) {
	var out []string
	for _, n := range names {
		if !imageName.MatchString(n) {
			return nil, fmt.Errorf("unknown picture %q", n)
		}
		p := filepath.Join(s.draftImageDir(), n)
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("picture %s is gone: attach it again", n)
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Server) saveDraftImage(raw []byte) (string, error) {
	kind := imageKind(raw)
	if kind == "" {
		return "", errors.New("attach a PNG, JPEG, GIF or WebP picture")
	}
	dir := s.draftImageDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if old, err := os.ReadDir(dir); err == nil {
		for _, e := range old {
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 7*24*time.Hour {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	var rnd [3]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("%s-%s.%s", time.Now().Format("20060102-150405"), hex.EncodeToString(rnd[:]), kind)
	return name, os.WriteFile(filepath.Join(dir, name), raw, 0o600)
}

// readPictureFile reads a picture the page named by its path (a file copied
// in the file manager).
func readPictureFile(path string) ([]byte, int, error) {
	p := strings.TrimPrefix(strings.TrimSpace(path), "file://")
	if !filepath.IsAbs(p) {
		return nil, 400, errors.New("not a file on this computer")
	}
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, 400, errors.New("can't read " + p)
	}
	if fi.Size() > maxImage {
		return nil, http.StatusRequestEntityTooLarge, errors.New("the picture is too large (10 MB at most)")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, 400, err
	}
	return raw, 0, nil
}

func (s *Server) draftImageRoutes(mux *http.ServeMux) {
	// Body: {"data": base64 or data: URL} or {"path": a picture file}.
	mux.HandleFunc("POST /api/v1/images", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Data, Path string }
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxImage*4/3+4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorBody{Error: "the picture is too large (10 MB at most)"})
			return
		}
		var raw []byte
		if req.Path != "" {
			b, code, err := readPictureFile(req.Path)
			if err != nil {
				writeJSON(w, code, errorBody{Error: err.Error()})
				return
			}
			raw = b
		} else {
			data := req.Data
			if i := strings.Index(data, ","); strings.HasPrefix(data, "data:") && i > 0 {
				data = data[i+1:]
			}
			b, err := base64.StdEncoding.DecodeString(data)
			if err != nil || len(b) == 0 {
				writeJSON(w, http.StatusBadRequest, errorBody{Error: "that is not a picture"})
				return
			}
			raw = b
		}
		name, err := s.saveDraftImage(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
			return
		}
		writeJSON(w, 200, map[string]string{"name": name})
	})
	mux.HandleFunc("GET /api/v1/images/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !imageName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeFile(w, r, filepath.Join(s.draftImageDir(), name))
	})
}
