package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWeb(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"index.html": "PAGE", "assets/a-1.js": "CODE", "icon.svg": "ICON"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		_ = os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	}
	h := serveWeb(dir, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("API")) }))
	for path, want := range map[string]struct {
		code int
		body string
		page bool
	}{
		"/": {200, "PAGE", true}, "/settings/apps": {200, "PAGE", true}, "/assets": {200, "PAGE", true}, "/assets/a-1.js": {200, "CODE", false},
		"/assets/old.js": {404, "", false}, "/icon.svg": {200, "ICON", false}, "/v1/system/me": {200, "API", false}, "/health": {200, "API", false},
		"/../../etc/passwd": {400, "", true},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.URL.Path = path
		h.ServeHTTP(w, r)
		if w.Code != want.code || !strings.Contains(w.Body.String(), want.body) || (w.Header().Get("Content-Security-Policy") != "") != want.page {
			t.Errorf("%s: %d %s %v", path, w.Code, w.Body, w.Header())
		}
	}
}
