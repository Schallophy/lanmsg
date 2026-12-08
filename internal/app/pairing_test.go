package app

import (
	"context"
	"net"
	"testing"
	"time"

	"lanmsg/internal/identity"
	"lanmsg/internal/log"
	"lanmsg/internal/record"
	"lanmsg/internal/secret"
	"lanmsg/internal/store"
	"lanmsg/internal/transport"
)

// newNodeWithoutSecret creates a node that has not paired with anyone yet.
func newNodeWithoutSecret(t *testing.T) (*App, *store.Store) {
	t.Helper()
	st, err := store.OpenAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	id, err := identity.New()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	a.id = id
	a.log, err = log.New(log.Options{Store: st, Identity: id})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, st
}

// TestPairingJoinsTheLog runs the whole path a fresh node takes: it has no
// secret, it pairs with a node that has one, and it then holds the log.
func TestPairingJoinsTheLog(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	// Alice has a secret and has written something.
	alice, _ := newNodeWithSecret(t, sec)
	if err := alice.SendText("the log so far", nil); err != nil {
		t.Fatal(err)
	}

	// Bob has nothing.
	bob, bobStore := newNodeWithoutSecret(t)

	// Bob dials Alice with no proof; Alice offers her invite.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()

	alice.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		return ApprovalAllow
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go alice.handleInbound(conn)
		}
	}()
	waitForPort(t, addr)

	code, _, err := transport.DialPairing(ctx, addr, transport.HandshakeInfo{
		NodeID: bob.nodeID(),
		Name:   "NodeB",
	}, nil)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	if code == "" {
		t.Fatal("no invite code came back")
	}

	// Adopting the invite must give Bob the secret and let him connect.
	if err := bob.SetInviteCode(code); err != nil {
		t.Fatalf("adopt invite: %v", err)
	}
	if !bob.HasSecret() {
		t.Fatal("bob still has no secret")
	}
	if bob.Fingerprint() != alice.Fingerprint() {
		t.Fatalf("fingerprints differ: %s vs %s", bob.Fingerprint(), alice.Fingerprint())
	}

	connect(t, alice, bob, sec)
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
}

// TestAKeyMismatchIsNotAPairingRequest checks that a node which holds the
// wrong secret is not quietly given a new one.
//
// The difference matters: a wrong secret is a mistake or an attacker, and
// handing out the invite would paper over it.
// TestADifferentKeyIsRefusedWhenTheUserSaysNo checks where the boundary is
// now that keys are automatic.
//
// A node with a different key is no longer turned away on sight: it is
// asking to join this log, and the user decides. What must not happen is the
// invite being handed over without that answer.
func TestADifferentKeyIsRefusedWhenTheUserSaysNo(t *testing.T) {
	ctx := context.Background()
	aliceSecret, _ := secret.New()

	alice, _ := newNodeWithSecret(t, aliceSecret)
	alice.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		return ApprovalDeny
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go alice.handleInbound(conn)
		}
	}()
	waitForPort(t, addr)

	// A node holding a different key asks to join and is refused.
	_, _, err = transport.DialPairing(ctx, addr, transport.HandshakeInfo{NodeID: "stranger"}, nil)
	if err == nil {
		t.Fatal("a node was let in without the user agreeing")
	}
}

// TestADifferentKeyJoinsWhenAllowed checks the other half: the user said
// yes, so the stranger gets the key and becomes part of the log.
func TestADifferentKeyJoinsWhenAllowed(t *testing.T) {
	aliceSecret, _ := secret.New()

	alice, _ := newNodeWithSecret(t, aliceSecret)
	// Alice holds the log; Bob is the one joining.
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
	waitForPort(t, ln.Addr().String())

	bob, _ := newNodeWithoutSecret(t)
	// Bob has his own key from first run; asking replaces it.
	bobSecret, _ := secret.New()
	if err := bob.setSecret(bobSecret); err != nil {
		t.Fatal(err)
	}
	if err := bob.ConnectToPair(ln.Addr().String()); err != nil {
		t.Fatalf("join: %v", err)
	}
	if bob.Fingerprint() != alice.Fingerprint() {
		t.Fatalf("bob did not adopt alice's key: %s vs %s", bob.Fingerprint(), alice.Fingerprint())
	}
	// Bob's own key is kept, so anything he wrote before still reads.
	bob.mu.RLock()
	n := len(bob.oldSecrets)
	bob.mu.RUnlock()
	if n == 0 {
		t.Error("bob dropped the key he had before joining")
	}
}
