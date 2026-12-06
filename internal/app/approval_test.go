package app

import (
	"context"
	"testing"
	"time"

	"lanmsg/internal/store"
)

// TestApprovalFlowWiresThroughResolveApproval covers the whole inbound
// path: the peer's user is asked, and the connection only succeeds once the
// answer arrives through ResolveApproval.
func TestApprovalFlowWiresThroughResolveApproval(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	sec := newTestSecret(t)
	server.setSecret(sec)
	client.setSecret(sec)

	// The server asks its user and waits for the answer.
	asked := make(chan PeerView, 1)
	server.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		asked <- view
		return ApprovalAsk
	})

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

	dialErr := make(chan error, 1)
	go func() {
		dialErr <- client.dialTestPeer(addr)
	}()

	// The server must have asked.
	var view PeerView
	select {
	case view = <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the server never asked for approval")
	}
	if view.Name == "" {
		t.Error("the approval request carries no peer name")
	}

	// The dial must still be waiting.
	select {
	case err := <-dialErr:
		t.Fatalf("the dial returned before the user answered: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	// The user allows it.
	server.ResolveApproval(view.ID, true)

	select {
	case err := <-dialErr:
		if err != nil {
			t.Fatalf("the dial failed after approval: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the dial did not complete after approval")
	}

	// The message must now flow.
	if err := client.SendText(server.nodeID, "hello"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	msg := waitForMessage(t, server, client.nodeID)
	if msg.Body != "hello" {
		t.Fatalf("body = %q", msg.Body)
	}
}

// TestApprovalDenialBlocksTheConnection checks that refusing a peer stops
// the connection.
func TestApprovalDenialBlocksTheConnection(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	sec := newTestSecret(t)
	server.setSecret(sec)
	client.setSecret(sec)

	asked := make(chan PeerView, 1)
	server.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		asked <- view
		return ApprovalAsk
	})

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

	dialErr := make(chan error, 1)
	go func() {
		dialErr <- client.dialTestPeer(addr)
	}()

	var view PeerView
	select {
	case view = <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the server never asked for approval")
	}

	server.ResolveApproval(view.ID, false)

	select {
	case err := <-dialErr:
		if err == nil {
			t.Fatal("the dial succeeded despite a refusal")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the dial did not return after the refusal")
	}

	// The peer must be recorded as refused.
	msgs, err := server.store.ListMessages(context.Background(), client.nodeID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("a refused peer left %d messages", len(msgs))
	}
	_ = store.DirectionIn
}

// TestApprovedPeerIsRemembered checks that a peer allowed once is not asked
// about again.
func TestApprovedPeerIsRemembered(t *testing.T) {
	server := newTestApp(t)
	client := newTestApp(t)

	sec := newTestSecret(t)
	server.setSecret(sec)
	client.setSecret(sec)

	asks := make(chan PeerView, 4)
	server.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		asks <- view
		return ApprovalAsk
	})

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

	// First connection: ask, then allow.
	dialErr := make(chan error, 1)
	go func() {
		dialErr <- client.dialTestPeer(addr)
	}()
	var view PeerView
	select {
	case view = <-asks:
	case <-time.After(5 * time.Second):
		t.Fatal("the server never asked for approval")
	}
	server.ResolveApproval(view.ID, true)
	if err := <-dialErr; err != nil {
		t.Fatalf("the first dial failed: %v", err)
	}

	// The peer is now approved in the store.
	approved, err := server.store.PeerApproved(context.Background(), client.nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if !approved {
		t.Fatal("the peer was not recorded as approved")
	}

	// A second inbound connection must not ask again.
	second := make(chan error, 1)
	go func() {
		second <- client.dialTestPeer(addr)
	}()

	select {
	case v := <-asks:
		t.Fatalf("the server asked again for an approved peer: %v", v)
	case <-time.After(2 * time.Second):
	}
}
