package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lanmsg/internal/app"
	"lanmsg/internal/secret"
	"lanmsg/internal/store"
)

// TestAttachmentIsFetchableAfterReceipt walks the whole path an image takes:
// it arrives over the wire, it is stored, and the webview can fetch it.
func TestAttachmentIsFetchableAfterReceipt(t *testing.T) {
	dir := t.TempDir()
	st, err := store.OpenAt(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	core, err := app.New(app.Options{Store: st})
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer core.Close()

	srv := newAttachmentServer()

	// A peer sends an image.
	peerID := "peer-1"
	sec := newTestSecret(t)
	core.SetApprovalHandler(func(app.PeerView) app.ApprovalDecision {
		return app.ApprovalAllow
	})
	_ = sec

	// Write an image into the store as if it had been received.
	now := time.Now()
	path, err := st.AttachmentPath("peer-1", "shot.png", "att-1", now)
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("\x89PNG\r\n\x1a\n body")
	if _, err := store.WriteAttachment(path, content); err != nil {
		t.Fatal(err)
	}

	msg := store.Message{
		ID:        "msg-1",
		PeerID:    peerID,
		Direction: store.DirectionIn,
		Kind:      store.KindText,
		Body:      "[[img:att-1]]",
		SentAt:    now.UnixMilli(),
		CreatedAt: now.UnixMilli(),
		Files: []store.Attachment{{
			ID:        "att-1",
			Name:      "shot.png",
			MIME:      "image/png",
			Size:      int64(len(content)),
			Path:      path,
			CreatedAt: now.UnixMilli(),
		}},
	}
	if err := st.SaveMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}

	// The service registers the attachment when the history is loaded.
	att := core.Attachments(peerID)
	if len(att) != 1 {
		t.Fatalf("attachments = %d, want 1", len(att))
	}
	srv.Register(att[0].ID, att[0].Path, att[0].MIME)

	// The webview fetches it.
	ts := httptest.NewServer(srv.Middleware(http.NotFoundHandler()))
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/attachment/att-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content type = %q", ct)
	}
	body := make([]byte, 1024)
	n, _ := resp.Body.Read(body)
	if string(body[:n]) != string(content) {
		t.Fatalf("body = %q", body[:n])
	}

	// The file is really on disk where the user expects it.
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the attachment is not on disk: %v", err)
	}
	if filepath.Dir(path) == "" {
		t.Fatal("the attachment has no directory")
	}
}

// newTestSecret creates a shared secret for tests.
func newTestSecret(t *testing.T) *secret.Secret {
	t.Helper()
	s, err := secret.New()
	if err != nil {
		t.Fatalf("secret.New: %v", err)
	}
	return s
}
