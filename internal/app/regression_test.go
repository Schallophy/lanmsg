package app

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"lanmsg/internal/protocol"
	"lanmsg/internal/store"
)

// TestAttachmentPathsDoNotCollide checks that two files with the same name
// from the same peer on the same day get different paths.
//
// Without the id in the name, the second write would truncate the first.
func TestAttachmentPathsDoNotCollide(t *testing.T) {
	st, err := store.OpenAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now()
	first, err := st.AttachmentPath("peer", "shot.png", "id-one", now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.AttachmentPath("peer", "shot.png", "id-two", now)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("both attachments got the path %s", first)
	}

	// Writing the second must not touch the first.
	if err := os.WriteFile(first, []byte("FIRST"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("SECOND"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "FIRST" {
		t.Fatalf("the first file was overwritten: %q", got)
	}
}

// TestOutgoingAttachmentsGetDistinctPaths checks the same for images the
// user pastes.
func TestOutgoingAttachmentsGetDistinctPaths(t *testing.T) {
	a := newTestApp(t)

	first, err := a.SaveImageDataUrl("data:image/png;base64," + base64PNG(t))
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.SaveImageDataUrl("data:image/png;base64," + base64PNG(t))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("both pasted images got the path %s", first)
	}
}

// TestFileTransferRejectsOutOfOrderChunks checks that a peer cannot make a
// file look complete while leaving holes in it.
//
// Writing bytes 0-99 and then 50-149 covers 200 bytes by the old counter,
// but leaves bytes 150-199 unwritten.
func TestFileTransferRejectsOutOfOrderChunks(t *testing.T) {
	a := newTestApp(t)
	peerID := "peer-hole"

	a.beginFile(peerID, protocol.FileMeta{
		ID:   "hole",
		Name: "hole.bin",
		Size: 200,
	})
	defer a.abortPeerFiles(peerID)

	a.appendFileChunk(peerID, protocol.FileChunk{
		ID:     "hole",
		Offset: 0,
		Data:   make([]byte, 100),
	})
	// This chunk overlaps the first one and would leave a hole.
	a.appendFileChunk(peerID, protocol.FileChunk{
		ID:     "hole",
		Offset: 50,
		Data:   make([]byte, 100),
	})

	w := a.fileWriterFor(peerID, "hole")
	if w == nil {
		t.Fatal("the transfer is missing")
	}
	w.mu.Lock()
	offset := w.nextOffset
	w.mu.Unlock()
	if offset != 100 {
		t.Fatalf("nextOffset = %d, want 100: the overlapping chunk was accepted", offset)
	}

	// The transfer is not complete, so endFile must drop it.
	a.endFile(peerID, "hole")
	msgs, err := a.store.ListMessages(context.Background(), peerID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("an incomplete transfer produced %d messages", len(msgs))
	}
}

// TestOversizedTextIsRejected checks that a huge paste is refused instead of
// killing the connection.
func TestOversizedTextIsRejected(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	sec := newTestSecret(t)
	server.setSecret(sec)
	client.setSecret(sec)
	server.SetApprovalHandler(func(PeerView) ApprovalDecision { return ApprovalAllow })

	connectPair(t, server, client)

	huge := strings.Repeat("x", MaxTextSize+1)
	err := client.SendText(server.nodeID, huge)
	if err == nil {
		t.Fatal("an oversized message was accepted")
	}
	if !strings.Contains(err.Error(), "上限") {
		t.Fatalf("unexpected error: %v", err)
	}

	// The connection must still work.
	if err := client.SendText(server.nodeID, "still fine"); err != nil {
		t.Fatalf("the connection did not survive: %v", err)
	}
	msg := waitForMessage(t, server, client.nodeID)
	if msg.Body != "still fine" {
		t.Fatalf("body = %q", msg.Body)
	}
}

// TestSecondSessionReplacesTheFirst checks that a second connection to the
// same peer does not leak the first one.
func TestSecondSessionReplacesTheFirst(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	sec := newTestSecret(t)
	server.setSecret(sec)
	client.setSecret(sec)
	server.SetApprovalHandler(func(PeerView) ApprovalDecision { return ApprovalAllow })

	connectPair(t, server, client)

	server.mu.RLock()
	first := server.sessions[client.nodeID]
	server.mu.RUnlock()
	if first == nil {
		t.Fatal("no session was established")
	}

	// A second connection arrives.
	connectPair(t, server, client)

	server.mu.RLock()
	second := server.sessions[client.nodeID]
	server.mu.RUnlock()
	if second == nil {
		t.Fatal("the second session was not recorded")
	}
	if second == first {
		t.Fatal("the session was not replaced")
	}

	// The old session must be closed.
	select {
	case <-first.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the old session was left open")
	}
}

// base64PNG returns a tiny PNG as base64.
func base64PNG(t *testing.T) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(makePNG(t))
}
