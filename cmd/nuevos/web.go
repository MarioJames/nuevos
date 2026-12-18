package main

import (
	"net/http"
	"os"
	"path"
	"strings"
)

// The page may load only its own code, and it may show apps in frames. Apps run
// in a sandbox, see modules/apps. Nobody may show the page itself in a frame.
// 'wasm-unsafe-eval' lets the code highlighter compile its WebAssembly; it
// allows no eval of scripts.
const pagePolicy = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; font-src 'self' data:; " +
	"frame-src https: http://localhost:* http://127.0.0.1:*; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'"

// serveWeb serves the built interface from a directory. Addresses without a file are
// pages of the interface, so they get index.html.
func serveWeb(dir string, api http.Handler) http.Handler {
	if dir == "" {
		return api
	}
	root := os.DirFS(dir)
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/health" {
			api.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if strings.HasPrefix(name, "assets/") { // the build puts a hash into these names
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
			files.ServeHTTP(w, r)
			return
		}
		if f, err := root.Open(name); err == nil {
			info, err := f.Stat()
			f.Close()
			if err == nil && !info.IsDir() && name != "index.html" {
				files.ServeHTTP(w, r)
				return
			}
		}
		h.Set("Content-Security-Policy", pagePolicy)
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, root, "index.html")
	})
}
