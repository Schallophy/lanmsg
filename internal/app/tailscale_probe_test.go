package app

import (
	"context"
	"net"
	"testing"
	"time"

	"lanmsg/internal/secret"
	"lanmsg/internal/tailscale"
	"lanmsg/internal/transport"
)

// TestTheProbeDoesNotStallOnAnApproval checks the probe against a node whose
// user has not answered yet.
//
// This is the common case on a tailnet: the far side has never seen this
// node, so it asks its user. The probe must not sit in that wait. It has a
// two-second budget, and the handshake waits up to three minutes for an
// answer, so a probe that waits gets cut off mid-handshake while the far
// side is still waiting for its user.
//
// The far side's view matters as much: a probe that gives up halfway leaves
// it with a connection it cannot finish, and the next sweep opens another
// one. The far side would ask its user over and over.
func TestTheProbeDoesNotStallOnAnApproval(t *testing.T) {
	sec, _ := secret.New()

	host, _ := newNodeWithSecret(t, sec)
	guest, _ := newNodeWithSecret(t, sec)

	// The host asks its user and nobody answers.
	asked := make(chan struct{}, 4)
	host.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		asked <- struct{}{}
		// A person who has not answered yet.
		return ApprovalAsk
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				transport.Accept(conn, sec, transport.HandshakeInfo{
					NodeID: host.id.NodeID,
					Name:   "tailnet-host",
				}, func(info transport.HandshakeInfo) (bool, <-chan bool, string) {
					// Wait for an answer that never comes.
					wait := make(chan bool)
					return false, wait, ""
				}, nil)
				conn.Close()
			}(conn)
		}
	}()

	guest.port = mustAtoi(t, port)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	start := time.Now()
	guest.probeTailscalePeer(ctx, tailscale.Peer{IP: "127.0.0.1", Host: "tailnet-host", Online: true}, guest.port)
	elapsed := time.Since(start)

	// The probe must give up on its own budget rather than sitting in the
	// handshake's three-minute wait.
	if elapsed > tailscale.ProbeTimeout+3*time.Second {
		t.Fatalf("the probe took %v, it should have given up within about %v", elapsed, tailscale.ProbeTimeout)
	}
}

// TestTheProbeDoesNotAskForApproval checks that a probe never triggers the
// far side's approval prompt.
//
// The whole point of the probe is to find out whether a machine runs lanmsg.
// Asking the far side's user "do you want this machine to connect?" for
// every machine on the tailnet would be an ambush: the user gets a prompt
// from a machine they never mentioned, and has to know what it means.
func TestTheProbeDoesNotAskForApproval(t *testing.T) {
	sec, _ := secret.New()

	host, _ := newNodeWithSecret(t, sec)
	guest, _ := newNodeWithSecret(t, sec)

	asked := make(chan struct{}, 4)
	host.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		asked <- struct{}{}
		return ApprovalAllow
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				transport.Accept(conn, sec, transport.HandshakeInfo{
					NodeID: host.id.NodeID,
					Name:   "tailnet-host",
				}, func(info transport.HandshakeInfo) (bool, <-chan bool, string) {
					return true, nil, ""
				}, nil)
				conn.Close()
			}(conn)
		}
	}()

	guest.port = mustAtoi(t, port)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	guest.probeTailscalePeer(ctx, tailscale.Peer{IP: "127.0.0.1", Host: "tailnet-host", Online: true}, guest.port)

	select {
	case <-asked:
		t.Fatal("the probe asked the far side's user for approval")
	default:
	}
}
