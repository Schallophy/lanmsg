package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// attachmentServer serves received attachments to the webview.
//
// The frontend asks for an attachment by id under /attachment/<id>. The
// handler looks the id up and streams the file.
type attachmentServer struct {
	mu sync.RWMutex
	// paths maps an attachment id to its file on disk.
	paths map[string]string
	// mimes maps an attachment id to its content type.
	mimes map[string]string
}

// newAttachmentServer creates the handler.
func newAttachmentServer() *attachmentServer {
	return &attachmentServer{
		paths: map[string]string{},
		mimes: map[string]string{},
	}
}

// Register records where an attachment lives.
func (s *attachmentServer) Register(id, path, mime string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	s.paths[id] = path
	s.mimes[id] = mime
	s.mu.Unlock()
}

// Middleware serves /attachment/<id> and passes everything else on.
func (s *attachmentServer) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := strings.CutPrefix(r.URL.Path, "/attachment/")
		if !ok || id == "" {
			next.ServeHTTP(w, r)
			return
		}
		// The id is a map key, but reject anything that could look like a
		// path so that a crafted request cannot escape the map.
		if strings.ContainsAny(id, "/\\") {
			http.NotFound(w, r)
			return
		}
		s.serve(w, r, id)
	})
}

// serve writes the attachment with the given id.
func (s *attachmentServer) serve(w http.ResponseWriter, r *http.Request, id string) {
	s.mu.RLock()
	path, ok := s.paths[id]
	mime := s.mimes[id]
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}

	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", fmt.Sprint(info.Size()))
	// The webview only needs to read the file, never run it.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filepath.Base(path), info.ModTime(), f)
}
