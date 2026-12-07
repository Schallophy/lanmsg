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
	"lanmsg/internal/sync"
	"lanmsg/internal/transport"
)

// TestTwoNodesSyncOverARealConnection wires two nodes together over a real
// TCP connection and checks that a record written on one arrives on the
// other.
//
// The discovery layer is left out: it needs mDNS, which the network may
// filter. Everything else is the real code path.
func TestTwoNodesSyncOverARealConnection(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	alice, _ := newNodeWithSecret(t, sec)
	bob, _ := newNodeWithSecret(t, sec)

	// Alice listens; Bob dials.
	ln, err := listenLocal(t)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()

	go func() {
		// Accept in a loop: the readiness probe below also connects.
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				sess, _, err := transport.Accept(conn, sec, transport.HandshakeInfo{NodeID: alice.id.NodeID},
					func(transport.HandshakeInfo) (bool, <-chan bool, string) { return true, nil, "" }, nil)
				if err != nil {
					return
				}
				alice.onSessionEstablished(bob.id.NodeID, sess, transport.HandshakeInfo{
					NodeID: bob.id.NodeID,
					Name:   "NodeB",
				})
				alice.greet(sess)
			}(conn)
		}
	}()

	// Wait for the listener, then dial.
	waitForPort(t, addr)
	sess, _, err := transport.Dial(ctx, addr, sec, transport.HandshakeInfo{NodeID: bob.id.NodeID}, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	bob.onSessionEstablished(alice.id.NodeID, sess, transport.HandshakeInfo{
		NodeID: alice.id.NodeID,
		Name:   "NodeA",
	})
	bob.greet(sess)

	// Give the exchange a moment to settle.
	time.Sleep(500 * time.Millisecond)

	// Alice writes something.
	if err := alice.SendText("hello from alice", nil); err != nil {
		t.Fatalf("send: %v", err)
	}

	// Bob must receive it.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		records, err := bob.log.Records(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range records {
			if rec.Kind != record.KindText || rec.ID.Origin != alice.id.NodeID {
				continue
			}
			// The body travels encrypted, so it has to be decrypted before
			// it can be compared.
			plain, err := log.DecryptBody(sec.Bytes(), rec.Body)
			if err != nil {
				t.Fatalf("decrypt: %v", err)
			}
			if string(plain) != "hello from alice" {
				t.Fatalf("body = %q", plain)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the record never arrived")
}

// newNodeWithSecret creates a node with a shared secret.
func newNodeWithSecret(t *testing.T, sec *secret.Secret) (*App, *store.Store) {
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
	a.secret = sec
	a.log, err = log.New(log.Options{Store: st, Identity: id, Secret: sec.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, st
}

// listenLocal opens a listener on a free port.
func listenLocal(t *testing.T) (net.Listener, error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { ln.Close() })
	return ln, nil
}

// waitForPort waits until the address accepts connections.
func waitForPort(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.Dial("tcp", addr)
		if err == nil {
			conn.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("could not reach %s", addr)
}

var _ = sync.KindHello
