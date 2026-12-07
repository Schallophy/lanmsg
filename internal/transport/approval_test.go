package transport

import (
	"context"
	"net"
	"testing"
	"time"

	"lanmsg/internal/secret"
)

// TestApprovalPendingThenAllowed covers the case where the peer waits for
// its user to approve the connection.
//
// The server sends a pending ack, the client keeps the connection open and
// waits, and the handshake succeeds once the user allows it.
func TestApprovalPendingThenAllowed(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	decision := make(chan bool, 1)
	pendingSeen := make(chan struct{}, 1)
	serverReady := make(chan *Session, 1)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		sess, _, err := Accept(conn, sec, HandshakeInfo{NodeID: "server"}, func(HandshakeInfo) (bool, <-chan bool, string) {
			pendingSeen <- struct{}{}
			return false, decision, ""
		}, nil)
		if err != nil {
			return
		}
		serverReady <- sess
	}()

	pendingNotified := make(chan struct{}, 1)
	result := make(chan struct {
		sess *Session
		err  error
	}, 1)

	go func() {
		sess, _, err := Dial(context.Background(), ln.Addr().String(), sec, HandshakeInfo{NodeID: "client"},
			func() { pendingNotified <- struct{}{} })
		result <- struct {
			sess *Session
			err  error
		}{sess, err}
	}()

	// The server must have asked for approval.
	select {
	case <-pendingSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("the server never asked for approval")
	}

	// The client must have been told that the peer is waiting.
	select {
	case <-pendingNotified:
	case <-time.After(3 * time.Second):
		t.Fatal("the client was not told the peer is waiting")
	}

	// The dial must still be waiting for the user's answer.
	select {
	case r := <-result:
		t.Fatalf("the dial returned before the user answered: %v", r.err)
	case <-time.After(300 * time.Millisecond):
	}

	// Now the user allows it.
	decision <- true

	select {
	case r := <-result:
		if r.err != nil {
			t.Fatalf("Dial: %v", r.err)
		}
		if r.sess == nil {
			t.Fatal("no session was returned")
		}
		r.sess.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("the dial did not return after the approval")
	}

	select {
	case s := <-serverReady:
		s.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("the server did not establish a session")
	}
}

// TestApprovalPendingThenDenied checks that a refused approval fails the
// handshake rather than hanging.
func TestApprovalPendingThenDenied(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	decision := make(chan bool, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		Accept(conn, sec, HandshakeInfo{NodeID: "server"}, func(HandshakeInfo) (bool, <-chan bool, string) {
			return false, decision, ""
		}, nil)
	}()

	result := make(chan error, 1)
	go func() {
		_, _, err := Dial(context.Background(), ln.Addr().String(), sec, HandshakeInfo{NodeID: "client"}, nil)
		result <- err
	}()

	// Give the server a moment to ask, then refuse.
	time.Sleep(300 * time.Millisecond)
	decision <- false

	select {
	case err := <-result:
		if err == nil {
			t.Fatal("the dial succeeded despite a refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the dial did not return after the refusal")
	}
}
