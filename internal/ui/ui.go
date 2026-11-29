// Package ui serves ORBYTE's desktop interface: static files compiled into
// the binary, talking to the daemon's API on the same origin.
package ui

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static
var files embed.FS

// Handler serves index.html at "/" and the other static files by name.
func Handler() http.Handler {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'")
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	})
}

// Icon is ORBYTE's logo as SVG, for the Linux desktop entry.
func Icon() []byte {
	b, _ := files.ReadFile("static/logo.svg")
	return b
}
