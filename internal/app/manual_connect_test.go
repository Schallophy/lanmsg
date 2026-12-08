package app

import (
	"context"
	"net"
	"testing"
	"time"

	"lanmsg/internal/record"
	"lanmsg/internal/secret"
)

// TestManualConnectReachesTheLog checks the fallback for networks where
// mDNS does not work: the user types an address, and the log still syncs.
//
// This is the path that matters when a Tailscale extension or a locked-down
// Wi-Fi drops multicast.
func TestManualConnectReachesTheLog(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	alice, _ := newNodeWithSecret(t, sec)
	bob, bobStore := newNodeWithSecret(t, sec)

	// Alice listens on a real port and accepts without asking.
	alice.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		return ApprovalAllow
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go alice.handleInbound(conn)
		}
	}()
	addr := ln.Addr().String()

	// Alice writes before Bob is connected.
	if err := alice.SendText("written before the connection", nil); err != nil {
		t.Fatal(err)
	}

	// Bob connects by address, with no discovery at all.
	if err := bob.ConnectTo(addr); err != nil {
		t.Fatalf("ConnectTo: %v", err)
	}

	// The log fills in.
	waitFor(t, 15*time.Second, func() bool {
		records, err := bobStore.Records(ctx, 100)
		if err != nil {
			return false
		}
		for _, rec := range records {
			if rec.Kind == record.KindText && rec.ID.Origin == alice.id.NodeID {
				return true
			}
		}
		return false
	})

	// And the peer is in the list, so it is retried like a discovered one.
	var found bool
	for _, p := range bob.Peers() {
		if p.ID == alice.id.NodeID {
			found = true
			if p.Address != addr {
				t.Errorf("peer address = %q, want %q", p.Address, addr)
			}
		}
	}
	if !found {
		t.Errorf("the manually connected peer is not in the list")
	}
}

// TestManualConnectNeedsASecret checks that a node with nothing cannot dial.
func TestManualConnectNeedsASecret(t *testing.T) {
	a, _ := newNodeWithoutSecret(t)
	if err := a.ConnectTo("127.0.0.1:51999"); err == nil {
		t.Fatal("a node with no secret dialled anyway")
	}
}

// TestManualPairAdoptsTheInvite checks the manual version of pairing.
func TestManualPairAdoptsTheInvite(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}
	alice, _ := newNodeWithSecret(t, sec)
	// The host has history, so it is the log the other side joins.
	if err := alice.SendText("existing history", nil); err != nil {
		t.Fatal(err)
	}
	alice.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		return ApprovalAllow
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go alice.handleInbound(conn)
		}
	}()

	bob, _ := newNodeWithoutSecret(t)
	if err := bob.ConnectToPair(ln.Addr().String()); err != nil {
		t.Fatalf("ConnectToPair: %v", err)
	}
	if !bob.HasSecret() {
		t.Fatal("bob still has no secret")
	}
	if bob.Fingerprint() != alice.Fingerprint() {
		t.Fatalf("fingerprints differ: %s vs %s", bob.Fingerprint(), alice.Fingerprint())
	}
}
