package app

import (
	"os"
	"path/filepath"
	"testing"

	"lanmsg/internal/protocol"
	"lanmsg/internal/store"
)

// TestFileTransferRejectsOutOfBoundsChunks checks that a peer cannot write
// past the size it declared.
func TestFileTransferRejectsOutOfBoundsChunks(t *testing.T) {
	a := newTestApp(t)
	peerID := "peer-1"

	a.beginFile(peerID, protocol.FileMeta{
		ID:   "file-1",
		Name: "small.bin",
		Size: 10,
	})
	defer a.abortPeerFiles(peerID)

	// A chunk that reaches past the declared size must be refused.
	a.appendFileChunk(peerID, protocol.FileChunk{
		ID:     "file-1",
		Offset: 5,
		Data:   make([]byte, 100),
	})

	// A negative offset must be refused too.
	a.appendFileChunk(peerID, protocol.FileChunk{
		ID:     "file-1",
		Offset: -1,
		Data:   []byte("x"),
	})

	w := a.fileWriterFor(peerID, "file-1")
	if w == nil {
		t.Fatal("the transfer is missing")
	}
	w.mu.Lock()
	size := w.nextOffset
	w.mu.Unlock()
	if size != 0 {
		t.Fatalf("size = %d, want 0: out-of-bounds writes were accepted", size)
	}
}

// TestFileTransferDiscardsIncompleteFiles checks that a transfer that stops
// early does not leave a broken attachment behind.
func TestFileTransferDiscardsIncompleteFiles(t *testing.T) {
	a := newTestApp(t)
	peerID := "peer-2"

	a.beginFile(peerID, protocol.FileMeta{
		ID:   "file-2",
		Name: "partial.bin",
		Size: 100,
	})
	a.appendFileChunk(peerID, protocol.FileChunk{
		ID:     "file-2",
		Offset: 0,
		Data:   []byte("only half"),
	})

	w := a.fileWriterFor(peerID, "file-2")
	if w == nil {
		t.Fatal("the transfer is missing")
	}
	path := w.path

	a.endFile(peerID, "file-2")

	// The partial file must be gone.
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the partial file was left on disk: %v", err)
	}

	// No message must have been recorded.
	msgs, err := a.store.ListMessages(t.Context(), peerID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("an incomplete transfer produced %d messages", len(msgs))
	}
}

// TestFileTransferKeepsCompleteFiles checks the happy path.
func TestFileTransferKeepsCompleteFiles(t *testing.T) {
	a := newTestApp(t)
	peerID := "peer-3"
	content := []byte("complete content")

	a.beginFile(peerID, protocol.FileMeta{
		ID:   "file-3",
		Name: "good.bin",
		Size: int64(len(content)),
	})
	a.appendFileChunk(peerID, protocol.FileChunk{
		ID:     "file-3",
		Offset: 0,
		Data:   content,
	})
	a.endFile(peerID, "file-3")

	msgs, err := a.store.ListMessages(t.Context(), peerID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	if msgs[0].Kind != store.KindFile {
		t.Fatalf("kind = %s", msgs[0].Kind)
	}
	got, err := os.ReadFile(msgs[0].Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(content) {
		t.Fatalf("content = %q", got)
	}
}

// TestAbortedTransfersAreCleanedUp checks that a dropped connection does not
// leave a writer behind.
func TestAbortedTransfersAreCleanedUp(t *testing.T) {
	a := newTestApp(t)
	peerID := "peer-4"

	a.beginFile(peerID, protocol.FileMeta{
		ID:   "file-4",
		Name: "dropped.bin",
		Size: 50,
	})
	w := a.fileWriterFor(peerID, "file-4")
	if w == nil {
		t.Fatal("the transfer is missing")
	}
	path := w.path

	a.abortPeerFiles(peerID)

	if a.fileWriterFor(peerID, "file-4") != nil {
		t.Fatal("the writer was not removed")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the partial file was left on disk: %v", err)
	}
	// The directory should be empty.
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%d files left in %s", len(entries), dir)
	}
}

// fileWriterFor returns the writer for a transfer, for tests.
func (a *App) fileWriterFor(peerID, id string) *fileWriter {
	a.fileMu.Lock()
	defer a.fileMu.Unlock()
	return a.fileWriters[peerID+"/"+id]
}
