package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"lanmsg/internal/record"
	"lanmsg/internal/secret"
	"lanmsg/internal/store"
)

// newApp creates an app backed by a temporary store.
func newApp(t *testing.T) *App {
	t.Helper()
	st, err := store.OpenAt(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	a, err := New(Options{Store: st})
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// startApp creates an app with a shared secret and starts it.
func startApp(t *testing.T, sec *secret.Secret) *App {
	t.Helper()
	a := newApp(t)
	if sec != nil {
		if err := a.SetInviteCode(sec.InviteCode()); err != nil {
			t.Fatalf("set invite: %v", err)
		}
	}
	a.SetApprovalHandler(func(PeerView) ApprovalDecision { return ApprovalAllow })
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	return a
}

func TestWritingAMessagePutsItInTheLog(t *testing.T) {
	a := newApp(t)
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}

	if err := a.SendText("hello", nil); err != nil {
		t.Fatalf("send: %v", err)
	}

	views, err := a.Records(100)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 {
		t.Fatalf("records = %d, want 1", len(views))
	}
	if views[0].Body != "hello" {
		t.Fatalf("body = %q", views[0].Body)
	}
	if views[0].Kind != string(record.KindText) {
		t.Fatalf("kind = %s", views[0].Kind)
	}
}

func TestTheBodyIsEncryptedWithTheSecret(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}
	a := startApp(t, sec)

	if err := a.SendText("a private note", nil); err != nil {
		t.Fatal(err)
	}

	// What is stored is not the text.
	records, err := a.log.Records(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d", len(records))
	}
	if string(records[0].Body) == "a private note" {
		t.Fatal("the body was stored in the clear")
	}

	// The GUI view decrypts it.
	views, err := a.Records(100)
	if err != nil {
		t.Fatal(err)
	}
	if views[0].Body != "a private note" {
		t.Fatalf("body = %q", views[0].Body)
	}
}

func TestDeletingARecordRemovesItsContent(t *testing.T) {
	a := newApp(t)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	if err := a.SendText("to be deleted", nil); err != nil {
		t.Fatal(err)
	}
	views, _ := a.Records(100)
	if len(views) != 1 {
		t.Fatalf("records = %d", len(views))
	}
	id, ok := parseID(views[0].ID)
	if !ok {
		t.Fatalf("the id %q does not parse", views[0].ID)
	}

	if err := a.DeleteRecord(id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// The tombstone is written a moment later, merged with any other
	// deletions; wait for it before looking.
	a.log.FlushDeletes(context.Background())

	// The content is gone, but the tombstone is in the log.
	views, _ = a.Records(100)
	if len(views) != 2 {
		t.Fatalf("records = %d, want 2", len(views))
	}
	for _, v := range views {
		if v.ID == views[0].ID && v.Body == "to be deleted" {
			t.Fatal("the content survived")
		}
	}
}

func TestOnlyTheAuthorCanDeleteARecord(t *testing.T) {
	a := newApp(t)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	err := a.DeleteRecord(record.ID{Origin: "someone-else", Seq: 1})
	if err == nil {
		t.Fatal("another node's record was deleted")
	}
}

func TestSendingAnImageStoresItsBytes(t *testing.T) {
	a := newApp(t)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	// A tiny PNG.
	png := []byte("\x89PNG\r\n\x1a\n not really a png but it does not matter")
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, png, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := a.SendImage(path); err != nil {
		t.Fatalf("send image: %v", err)
	}

	views, _ := a.Records(100)
	if len(views) != 1 {
		t.Fatalf("records = %d", len(views))
	}
	if len(views[0].Files) != 1 {
		t.Fatalf("files = %d, want 1", len(views[0].Files))
	}
	if views[0].Files[0].Name != "shot.png" {
		t.Fatalf("name = %s", views[0].Files[0].Name)
	}
	if views[0].Files[0].ImageURL == "" {
		t.Error("the image has no url")
	}
}

func TestSendingAFileStoresItsBytes(t *testing.T) {
	a := newApp(t)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	content := []byte("report line one\nline two\n")
	path := filepath.Join(t.TempDir(), "report.log")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := a.SendFile(path); err != nil {
		t.Fatalf("send file: %v", err)
	}

	views, _ := a.Records(100)
	if len(views) != 1 {
		t.Fatalf("records = %d", len(views))
	}
	if views[0].Kind != string(record.KindFile) {
		t.Fatalf("kind = %s", views[0].Kind)
	}
	if len(views[0].Files) != 1 {
		t.Fatalf("files = %d", len(views[0].Files))
	}
	if views[0].Files[0].Size != int64(len(content)) {
		t.Fatalf("size = %d, want %d", views[0].Files[0].Size, len(content))
	}
}

func TestAnOversizedMessageIsRefused(t *testing.T) {
	a := newApp(t)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	huge := make([]byte, MaxTextSize+1)
	for i := range huge {
		huge[i] = 'x'
	}
	if err := a.SendText(string(huge), nil); err == nil {
		t.Fatal("an oversized message was accepted")
	}

	// The log is untouched.
	views, _ := a.Records(100)
	if len(views) != 0 {
		t.Fatalf("records = %d, want 0", len(views))
	}
}

func TestTheIdentitySurvivesARestart(t *testing.T) {
	dir := t.TempDir()

	first, err := store.OpenAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{Store: first})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	id, _ := a.Identity()
	a.Close()
	first.Close()

	// A second run finds the same identity, so the records it writes keep
	// the same origin.
	second, err := store.OpenAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	b, err := New(Options{Store: second})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	id2, _ := b.Identity()
	if id != id2 {
		t.Fatalf("the node id changed: %s -> %s", id, id2)
	}
	if a.PublicFingerprint() != b.PublicFingerprint() {
		t.Fatal("the public key changed")
	}
}

// parseID reads a record id written as "origin:seq".
func parseID(s string) (record.ID, bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			var seq uint64
			if _, err := fmt.Sscanf(s[i+1:], "%d", &seq); err != nil {
				return record.ID{}, false
			}
			return record.ID{Origin: s[:i], Seq: seq}, true
		}
	}
	return record.ID{}, false
}
