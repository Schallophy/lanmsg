package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAttachmentServerServesFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	content := []byte("\x89PNG\r\n\x1a\n fake png")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newAttachmentServer(nil)
	srv.Register("abc123", path, "image/png")

	// A known id is served.
	req := httptest.NewRequest(http.MethodGet, "/attachment/abc123", nil)
	rec := httptest.NewRecorder()
	srv.Middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != string(content) {
		t.Fatalf("body = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content type = %q", ct)
	}

	// An unknown id is not found.
	req = httptest.NewRequest(http.MethodGet, "/attachment/nope", nil)
	rec = httptest.NewRecorder()
	srv.Middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestAttachmentServerPassesOtherPathsThrough(t *testing.T) {
	srv := newAttachmentServer(nil)
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusTeapot)
	})

	req := httptest.NewRequest(http.MethodGet, "/main.js", nil)
	rec := httptest.NewRecorder()
	srv.Middleware(next).ServeHTTP(rec, req)

	if !called {
		t.Fatal("the request did not reach the next handler")
	}
	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d", rec.Code)
	}
}
