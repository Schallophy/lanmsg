package transport

import (
	"context"
	"net"
	"testing"

	"lanmsg/internal/secret"
)

// TestPairingHandsOutTheInvite checks the path a node with no secret takes.
//
// It cannot prove it holds the secret, because it has none. The far side
// offers the invite code instead, in the clear: there is nothing to encrypt
// it with yet.
func TestPairingHandsOutTheInvite(t *testing.T) {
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
		_, _, err = Accept(conn, sec, HandshakeInfo{NodeID: "server"}, func(HandshakeInfo) (bool, <-chan bool, string) {
			return true, nil, ""
		}, &PairingOffer{
			Invite: sec.InviteCode(),
			Allow: func(HandshakeInfo) (bool, <-chan bool, string) {
				return true, nil, ""
			},
		})
		if err != nil && err != ErrPaired {
			t.Errorf("Accept: %v", err)
		}
		conn.Close()
	}()

	code, peer, err := DialPairing(context.Background(), ln.Addr().String(),
		HandshakeInfo{NodeID: "client"}, nil)
	if err != nil {
		t.Fatalf("DialPairing: %v", err)
	}
	if code != sec.InviteCode() {
		t.Errorf("invite = %q, want %q", code, sec.InviteCode())
	}
	if peer.NodeID != "server" {
		t.Errorf("peer id = %q", peer.NodeID)
	}

	// The invite must actually work.
	if _, err := secret.ParseInviteCode(code); err != nil {
		t.Errorf("the invite does not parse: %v", err)
	}
}

// TestPairingCanBeRefused checks that the far side's user still decides.
func TestPairingCanBeRefused(t *testing.T) {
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
			return false, nil, ""
		}, &PairingOffer{
			Invite: sec.InviteCode(),
			Allow: func(HandshakeInfo) (bool, <-chan bool, string) {
				return false, nil, "不配对"
			},
		})
		conn.Close()
	}()

	if _, _, err := DialPairing(context.Background(), ln.Addr().String(),
		HandshakeInfo{NodeID: "client"}, nil); err == nil {
		t.Fatal("pairing succeeded against a node that refused")
	}
}

// TestPairingIsOffByDefault checks that a node that does not offer pairing
// still rejects a peer without the secret.
func TestPairingIsOffByDefault(t *testing.T) {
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
			return true, nil, ""
		}, nil)
		conn.Close()
	}()

	if _, _, err := DialPairing(context.Background(), ln.Addr().String(),
		HandshakeInfo{NodeID: "client"}, nil); err == nil {
		t.Fatal("pairing succeeded with a node that offers none")
	}
}
