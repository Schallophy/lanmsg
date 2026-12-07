package transport

import (
	"context"
	"net"
	"testing"
	"time"

	"lanmsg/internal/protocol"
	"lanmsg/internal/secret"
)

func testSecret(t *testing.T) *secret.Secret {
	t.Helper()
	s, err := secret.New()
	if err != nil {
		t.Fatalf("secret.New: %v", err)
	}
	return s
}

func TestSessionRoundTrip(t *testing.T) {
	sec := testSecret(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	serverReady := make(chan *Session, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		sess, _, err := Accept(conn, sec, HandshakeInfo{NodeID: "server", Name: "server"}, func(HandshakeInfo) (bool, <-chan bool, string) {
			return true, nil, ""
		}, nil)
		if err != nil {
			t.Errorf("Accept: %v", err)
			return
		}
		serverReady <- sess
	}()

	client, peer, err := Dial(context.Background(), ln.Addr().String(), sec, HandshakeInfo{NodeID: "client", Name: "client"}, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	srv := <-serverReady
	defer srv.Close()

	if peer.Name != "server" {
		t.Fatalf("peer name = %q, want server", peer.Name)
	}

	// Client sends, server receives.
	go func() {
		payload := []byte("hello 世界")
		client.Write(protocol.Frame{Type: protocol.TypeText, Payload: payload})
	}()

	frame, err := srv.Read()
	if err != nil {
		t.Fatalf("srv.Read: %v", err)
	}
	if frame.Type != protocol.TypeText {
		t.Fatalf("frame type = %s, want text", frame.Type)
	}
	if string(frame.Payload) != "hello 世界" {
		t.Fatalf("payload = %q", frame.Payload)
	}

	// Server replies, client receives.
	go func() {
		srv.Write(protocol.Frame{Type: protocol.TypeText, Payload: []byte("pong")})
	}()
	frame, err = client.Read()
	if err != nil {
		t.Fatalf("client.Read: %v", err)
	}
	if string(frame.Payload) != "pong" {
		t.Fatalf("payload = %q", frame.Payload)
	}
}

func TestHandshakeRejectsWrongSecret(t *testing.T) {
	serverSecret := testSecret(t)
	clientSecret := testSecret(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		Accept(conn, serverSecret, HandshakeInfo{NodeID: "server"}, func(HandshakeInfo) (bool, <-chan bool, string) {
			return true, nil, ""
		}, nil)
	}()

	_, _, err = Dial(context.Background(), ln.Addr().String(), clientSecret, HandshakeInfo{NodeID: "client"}, nil)
	if err == nil {
		t.Fatal("dial with the wrong secret succeeded")
	}
}

func TestHandshakeRequiresApproval(t *testing.T) {
	sec := testSecret(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		Accept(conn, sec, HandshakeInfo{NodeID: "server"}, func(HandshakeInfo) (bool, <-chan bool, string) {
			return false, nil, "denied by user"
		}, nil)
	}()

	_, _, err = Dial(context.Background(), ln.Addr().String(), sec, HandshakeInfo{NodeID: "client"}, nil)
	if err == nil {
		t.Fatal("dial succeeded despite denial")
	}
}

func TestLargeFrameSurvives(t *testing.T) {
	sec := testSecret(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	serverReady := make(chan *Session, 1)
	go func() {
		conn, _ := ln.Accept()
		sess, _, err := Accept(conn, sec, HandshakeInfo{}, func(HandshakeInfo) (bool, <-chan bool, string) { return true, nil, "" }, nil)
		if err != nil {
			t.Errorf("Accept: %v", err)
			return
		}
		serverReady <- sess
	}()

	client, _, err := Dial(context.Background(), ln.Addr().String(), sec, HandshakeInfo{}, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()
	srv := <-serverReady
	defer srv.Close()

	big := make([]byte, 1<<20)
	for i := range big {
		big[i] = byte(i % 251)
	}
	go func() {
		client.Write(protocol.Frame{Type: protocol.TypeFileChunk, Payload: big})
	}()
	frame, err := srv.Read()
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(frame.Payload) != len(big) {
		t.Fatalf("payload length = %d, want %d", len(frame.Payload), len(big))
	}
	for i := range big {
		if frame.Payload[i] != big[i] {
			t.Fatalf("payload differs at %d", i)
		}
	}
}

func TestSessionCloseUnblocksRead(t *testing.T) {
	sec := testSecret(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	serverReady := make(chan *Session, 1)
	go func() {
		conn, _ := ln.Accept()
		sess, _, err := Accept(conn, sec, HandshakeInfo{}, func(HandshakeInfo) (bool, <-chan bool, string) { return true, nil, "" }, nil)
		if err != nil {
			return
		}
		serverReady <- sess
	}()

	client, _, err := Dial(context.Background(), ln.Addr().String(), sec, HandshakeInfo{}, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	srv := <-serverReady

	done := make(chan struct{})
	go func() {
		client.Read()
		close(done)
	}()
	time.Sleep(100 * time.Millisecond)
	srv.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Read did not return after the peer closed")
	}
}
