// Package ui serves Orbyte's desktop interface: static files compiled into
// the binary, talking to the daemon's API on the same origin.
package ui

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed static
var files embed.FS

//go:embed phone
var phoneFiles embed.FS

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

// AgentIcon gives the served paths of an agent's icon: static/agents/<id>.svg
// (or .png) for both themes, or a pair, <id>-light and <id>-dark, for a mark
// that needs one per theme (a black logo vanishes on a dark window). Empty
// when the app has none.
func AgentIcon(id string) (icon, dark string) {
	find := func(name string) string {
		for _, ext := range []string{".svg", ".png"} {
			if _, err := fs.Stat(files, "static/agents/"+name+ext); err == nil {
				return "/agents/" + name + ext
			}
		}
		return ""
	}
	if l, d := find(id+"-light"), find(id+"-dark"); l != "" && d != "" {
		return l, d
	}
	return find(id), ""
}

// Icon is Orbyte's logo as SVG, for the Linux desktop entry.
func Icon() []byte {
	b, _ := files.ReadFile("static/logo.svg")
	return b
}

// PhoneHandler serves the phone app's files, with the fonts and logo shared
// with the desktop board.
func PhoneHandler() http.Handler {
	phone, err := fs.Sub(phoneFiles, "phone")
	if err != nil {
		panic(err)
	}
	static, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	phoneServer := http.FileServer(http.FS(phone))
	shared := http.FileServer(http.FS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/fonts/") || strings.HasPrefix(p, "/avatars/") || p == "/mark.svg" || p == "/mark-light.svg" || p == "/logo.svg" {
			shared.ServeHTTP(w, r)
			return
		}
		if p == "/manifest.json" {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		phoneServer.ServeHTTP(w, r)
	})
}
