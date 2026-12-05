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

	"github.com/yashsrivastavv/orbyte/internal/workspace"
)

// Pictures you attach to a message are saved in the agent's own folder
// (.orbyte/images, kept out of git) and their paths go in the message:
// Claude Code reads an image from a path the way it does a dragged-in file,
// and the folder is one it may read without asking.
const imageDir = ".orbyte/images"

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
