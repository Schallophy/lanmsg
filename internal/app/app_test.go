package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lanmsg/internal/store"
)

// newTestApp creates an App backed by a temporary store.
func newTestApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	st, err := store.OpenAt(dir)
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

// connectPair wires two apps together over a real TCP connection.
func connectPair(t *testing.T, server, client *App) {
	t.Helper()

	ln := mustListen(t)
	addr := ln.Addr().String()

	// Accept in a loop: the readiness probe below also opens a connection.
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go server.handleInbound(conn)
		}
	}()

	// Wait for the listener to be reachable.
	waitForDial(t, addr)
	if err := client.dialTestPeer(addr); err != nil {
		t.Fatalf("dial: %v", err)
	}
}

// waitForDial blocks until the address accepts connections.
//
// The probe connection is closed immediately and never speaks the protocol,
// so the server treats it as a handshake that never completes.
func waitForDial(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := netDial(addr)
		if err == nil {
			conn.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("could not reach %s", addr)
}

func TestTwoNodesExchangeText(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	// Both nodes share a secret.
	sec := newTestSecret(t)
	server.setSecret(sec)
	client.setSecret(sec)

	// The server accepts the client without asking the user.
	server.SetApprovalHandler(func(PeerView) ApprovalDecision { return ApprovalAllow })

	connectPair(t, server, client)

	// The client sends, the server receives.
	if err := client.SendText(server.nodeID, "hello 世界"); err != nil {
		t.Fatalf("SendText: %v", err)
	}

	msg := waitForMessage(t, server, client.nodeID)
	if msg.Body != "hello 世界" {
		t.Fatalf("body = %q, want %q", msg.Body, "hello 世界")
	}
	if msg.Direction != store.DirectionIn {
		t.Fatalf("direction = %s, want in", msg.Direction)
	}

	// The server replies.
	if err := server.SendText(client.nodeID, "pong"); err != nil {
		t.Fatalf("SendText back: %v", err)
	}

	// The server replies. The client receives it, so from the client's side
	// the direction is "in"; the conversation is keyed by the other node.
	reply := waitForMessage(t, client, server.nodeID)
	if reply.Body != "pong" {
		t.Fatalf("reply = %q", reply.Body)
	}
	if reply.Direction != store.DirectionIn {
		t.Fatalf("direction = %s, want in", reply.Direction)
	}

	// The client also has its own outgoing message in the same conversation.
	out, err := client.store.ListMessages(context.Background(), server.nodeID, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range out {
		if m.Direction == store.DirectionOut && m.Body == "hello 世界" {
			found = true
		}
	}
	if !found {
		t.Fatal("the outgoing message is not in the conversation")
	}
}

func TestTwoNodesExchangeFile(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	sec := newTestSecret(t)
	server.setSecret(sec)
	client.setSecret(sec)
	server.SetApprovalHandler(func(PeerView) ApprovalDecision { return ApprovalAllow })

	connectPair(t, server, client)

	// The client writes a file and sends it.
	src := filepath.Join(t.TempDir(), "report.log")
	content := []byte("line one\nline two\n")
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := client.SendFile(server.nodeID, src); err != nil {
		t.Fatalf("SendFile: %v", err)
	}

	msg := waitForFileMessage(t, server, client.nodeID)
	if msg.Kind != store.KindFile {
		t.Fatalf("kind = %s, want file", msg.Kind)
	}
	if len(msg.Files) != 1 {
		t.Fatalf("files = %d, want 1", len(msg.Files))
	}
	got, err := os.ReadFile(msg.Files[0].Path)
	if err != nil {
		t.Fatalf("read received file: %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("content = %q, want %q", got, content)
	}
	if msg.Files[0].Size != int64(len(content)) {
		t.Fatalf("size = %d, want %d", msg.Files[0].Size, len(content))
	}
}

func TestTwoNodesExchangeImage(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	sec := newTestSecret(t)
	server.setSecret(sec)
	client.setSecret(sec)
	server.SetApprovalHandler(func(PeerView) ApprovalDecision { return ApprovalAllow })

	connectPair(t, server, client)

	src := filepath.Join(t.TempDir(), "shot.png")
	png := makePNG(t)
	if err := os.WriteFile(src, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := client.SendImage(server.nodeID, src); err != nil {
		t.Fatalf("SendImage: %v", err)
	}

	msg := waitForImageMessage(t, server, client.nodeID)
	if len(msg.Files) != 1 {
		t.Fatalf("files = %d, want 1", len(msg.Files))
	}
	if msg.Files[0].MIME != "image/png" {
		t.Fatalf("mime = %s", msg.Files[0].MIME)
	}
	got, err := os.ReadFile(msg.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("received image is empty")
	}
}

func TestMismatchedSecretIsRefused(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	server.setSecret(newTestSecret(t))
	client.setSecret(newTestSecret(t))
	server.SetApprovalHandler(func(PeerView) ApprovalDecision { return ApprovalAllow })

	ln := mustListen(t)
	addr := ln.Addr().String()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go server.handleInbound(conn)
		}
	}()
	waitForDial(t, addr)

	err := client.dialTestPeer(addr)
	if err == nil {
		t.Fatal("dial with a mismatched secret succeeded")
	}
}

// waitForMessage waits for an incoming text message.
func waitForMessage(t *testing.T, a *App, peerID string) store.Message {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		msgs, err := a.store.ListMessages(context.Background(), peerID, 50)
		if err == nil {
			for _, m := range msgs {
				if m.Direction == store.DirectionIn && m.Kind == store.KindText {
					return m
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no message arrived from %s", peerID)
	return store.Message{}
}

// waitForFileMessage waits for an incoming file message.
func waitForFileMessage(t *testing.T, a *App, peerID string) store.Message {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		msgs, err := a.store.ListMessages(context.Background(), peerID, 50)
		if err == nil {
			for _, m := range msgs {
				if m.Direction == store.DirectionIn && m.Kind == store.KindFile && len(m.Files) > 0 {
					return m
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no file arrived from %s", peerID)
	return store.Message{}
}

// waitForImageMessage waits for an incoming image message.
func waitForImageMessage(t *testing.T, a *App, peerID string) store.Message {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		msgs, err := a.store.ListMessages(context.Background(), peerID, 50)
		if err == nil {
			for _, m := range msgs {
				if m.Direction == store.DirectionIn && len(m.Files) > 0 && m.Kind == store.KindText {
					return m
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no image arrived from %s", peerID)
	return store.Message{}
}
