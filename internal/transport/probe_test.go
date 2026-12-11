package transport

import (
	"context"
	"net"
	"testing"
	"time"

	"lanmsg/internal/secret"
)

// TestProbeIdentifiesANodeWithoutApproving checks the probe handshake.
//
// A probe asks who is there and hangs up. It must not ask the far side's
// user for approval: a sweep over a tailnet would otherwise put a prompt in
// front of the user for every machine on the network.
func TestProbeIdentifiesANodeWithoutApproving(t *testing.T) {
	sec, _ := secret.New()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	asked := make(chan struct{}, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				_, _, err := Accept(conn, sec, HandshakeInfo{
					NodeID:  "host",
					Name:    "the-host",
					Records: 12,
				}, func(info HandshakeInfo) (bool, <-chan bool, string) {
					asked <- struct{}{}
					return true, nil, ""
				}, nil)
				if err != nil {
					return
				}
				conn.Close()
			}(conn)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	peer, err := Probe(ctx, ln.Addr().String(), sec, HandshakeInfo{NodeID: "guest", Name: "the-guest"})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if peer.NodeID != "host" {
		t.Errorf("NodeID = %q", peer.NodeID)
	}
	if peer.Name != "the-host" {
		t.Errorf("Name = %q", peer.Name)
	}
	if peer.Records != 12 {
		t.Errorf("Records = %d, want 12", peer.Records)
	}

	select {
	case <-asked:
		t.Fatal("the probe asked the far side's user for approval")
	default:
	}
}

// TestProbeAnswersAcrossDifferentKeys checks that a probe identifies a node
// that holds a different secret.
//
// A node in another log cannot prove anything, but it can still say what it
// is. That is what lets the join rules work: the side with less history
// asks to join, and the far side's user is asked once, about joining.
func TestProbeAnswersAcrossDifferentKeys(t *testing.T) {
	mySecret, _ := secret.New()
	theirSecret, _ := secret.New()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	asked := make(chan struct{}, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				Accept(conn, theirSecret, HandshakeInfo{
					NodeID:  "host",
					Name:    "other-log",
					Records: 5,
				}, func(info HandshakeInfo) (bool, <-chan bool, string) {
					asked <- struct{}{}
					return true, nil, ""
				}, &PairingOffer{
					Invite:  theirSecret.InviteCode(),
					Records: 5,
					Allow: func(info HandshakeInfo) (bool, <-chan bool, string) {
						return true, nil, ""
					},
				})
				conn.Close()
			}(conn)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	peer, err := Probe(ctx, ln.Addr().String(), mySecret, HandshakeInfo{NodeID: "guest"})
	if err != nil {
		t.Fatalf("probe across keys: %v", err)
	}
	if peer.NodeID != "host" {
		t.Errorf("NodeID = %q", peer.NodeID)
	}
	if peer.Records != 5 {
		t.Errorf("Records = %d, want 5", peer.Records)
	}

	select {
	case <-asked:
		t.Fatal("the probe asked the far side's user about anything")
	default:
	}
}

// TestProbeFailsOnANothingThere checks that a machine with no lanmsg gives
// nothing back, quickly.
func TestProbeFailsOnANothingThere(t *testing.T) {
	sec, _ := secret.New()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := Probe(ctx, addr, sec, HandshakeInfo{NodeID: "guest"}); err == nil {
		t.Fatal("the probe answered when nothing was there")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("the probe took too long to fail")
	}
}
