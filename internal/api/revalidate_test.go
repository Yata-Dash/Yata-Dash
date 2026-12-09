package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestPageAndAssetsRevalidate: the page and static files say no-cache, so a
// browser asks before reusing its copy and an upgrade can't leave it on the
// old page, stylesheet or script; an unchanged file still answers 304, gzip
// or not, and a file an upgrade replaced answers 200 with its new content.
func TestPageAndAssetsRevalidate(t *testing.T) {
	d := testDeps(t)
	d.BaseDir = t.TempDir()
	files := map[string]string{"/": "templates/index.html", "/static/app.css": "static/app.css"}
	write := func(path, body string, mtime time.Time) {
		t.Helper()
		p := filepath.Join(d.BaseDir, filepath.FromSlash(files[path]))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	installed := time.Now().Add(-time.Hour).Truncate(time.Second)
	write("/", "<!doctype html><title>old</title>", installed)
	write("/static/app.css", "body{color:red}", installed)
	router := NewRouter(d)
	get := func(path, ifModifiedSince string, gz bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if ifModifiedSince != "" {
			req.Header.Set("If-Modified-Since", ifModifiedSince)
		}
		if gz {
			req.Header.Set("Accept-Encoding", "gzip")
		}
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}
	body := func(rr *httptest.ResponseRecorder) string {
		t.Helper()
		var r io.Reader = rr.Body
		if rr.Header().Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(rr.Body)
			if err != nil {
				t.Fatal(err)
			}
			r = zr
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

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

		for _, gz := range []bool{false, true} {
			if rr := get(path, lm, gz); rr.Code != http.StatusNotModified {
				t.Errorf("GET %s unchanged (gzip %v) = %d, want 304", path, gz, rr.Code)
			}
		}

		// An upgrade replaced the file: the copy the browser holds is out
		// of date, and asking about it brings the new one.
		fresh := "/* upgraded */ " + path
		write(path, fresh, installed.Add(time.Minute))
		for _, gz := range []bool{false, true} {
			rr := get(path, lm, gz)
			if rr.Code != http.StatusOK {
				t.Fatalf("GET %s after an upgrade (gzip %v) = %d, want 200", path, gz, rr.Code)
			}
			if gz && rr.Header().Get("Content-Encoding") != "gzip" {
				t.Errorf("GET %s with gzip wasn't compressed, so this doesn't test it", path)
			}
			if got := body(rr); got != fresh {
				t.Errorf("GET %s after an upgrade (gzip %v) = %q, want the new file", path, gz, got)
			}
			if cc := rr.Header().Get("Cache-Control"); cc != "no-cache" {
				t.Errorf("GET %s after an upgrade: Cache-Control = %q", path, cc)
			}
		}
	}
}
