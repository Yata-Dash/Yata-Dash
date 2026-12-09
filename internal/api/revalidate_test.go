package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestPageAndAssetsRevalidate: the page and static files say no-cache, so a
// browser asks before reusing its copy and an upgrade can't leave it on the
// old page, stylesheet or script; an unchanged file still answers 304.
func TestPageAndAssetsRevalidate(t *testing.T) {
	d := testDeps(t)
	d.BaseDir = t.TempDir()
	for name, body := range map[string]string{
		"templates/index.html": "<!doctype html><title>t</title>",
		"static/app.css":       "body{color:red}",
	} {
		p := filepath.Join(d.BaseDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	router := NewRouter(d)

	for _, path := range []string{"/", "/static/app.css"} {
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rr.Code)
		}
		if cc := rr.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s: Cache-Control = %q, want no-cache", path, cc)
		}
		lm := rr.Header().Get("Last-Modified")
		if lm == "" {
			t.Fatalf("GET %s: no Last-Modified to revalidate against", path)
		}

		again := httptest.NewRequest(http.MethodGet, path, nil)
		again.Header.Set("If-Modified-Since", lm)
		rr = httptest.NewRecorder()
		router.ServeHTTP(rr, again)
		if rr.Code != http.StatusNotModified {
			t.Errorf("GET %s unchanged = %d, want 304", path, rr.Code)
		}
	}
}
