package app

import (
	"context"
	"net"
	"testing"
	"time"

	"lanmsg/internal/record"
	"lanmsg/internal/secret"
	"lanmsg/internal/transport"
)

// connect joins two nodes over a real TCP connection and returns the two
// sessions.
//
// It is the transport part of the sync exchange without mDNS, which the test
// network may filter.
func connect(t *testing.T, left, right *App, sec *secret.Secret) {
	t.Helper()
	ctx := context.Background()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	addr := ln.Addr().String()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				sess, _, err := transport.Accept(conn, sec, transport.HandshakeInfo{NodeID: left.id.NodeID},
					func(transport.HandshakeInfo) (bool, <-chan bool, string) { return true, nil, "" }, nil)
				if err != nil {
					return
				}
				left.onSessionEstablished(right.id.NodeID, sess, transport.HandshakeInfo{
					NodeID: right.id.NodeID,
					Name:   "peer",
				})
				left.greet(sess)
			}(conn)
		}
	}()

	waitForPort(t, addr)
	sess, _, err := transport.Dial(ctx, addr, sec, transport.HandshakeInfo{NodeID: right.id.NodeID}, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	right.onSessionEstablished(left.id.NodeID, sess, transport.HandshakeInfo{
		NodeID: left.id.NodeID,
		Name:   "peer",
	})
	right.greet(sess)
}

// TestARecordTravelsThroughAMiddleNode checks that the log reaches every
// node, not just the writer's direct peers.
//
// A is joined to B, and B to C. There is no A–C connection. A record written
// on A has to arrive at C because B passes it on.
func TestARecordTravelsThroughAMiddleNode(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	alice, _ := newNodeWithSecret(t, sec)
	bob, _ := newNodeWithSecret(t, sec)
	carol, carolStore := newNodeWithSecret(t, sec)

	connect(t, alice, bob, sec)
	connect(t, bob, carol, sec)
	time.Sleep(500 * time.Millisecond)

	if err := alice.SendText("passed along", nil); err != nil {
		t.Fatal(err)
	}

	waitFor(t, 15*time.Second, func() bool {
		records, err := carolStore.Records(ctx, 100)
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

// TestARecordIsNotSentBackToWhereItCameFrom checks that a relayed record does
// not bounce back to the node that sent it.
func TestARecordIsNotSentBackToWhereItCameFrom(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	alice, _ := newNodeWithSecret(t, sec)
	bob, _ := newNodeWithSecret(t, sec)

	connect(t, alice, bob, sec)
	time.Sleep(500 * time.Millisecond)

	if err := alice.SendText("only once", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool {
		records, _ := bob.log.Records(ctx, 100)
		for _, rec := range records {
			if rec.ID.Origin == alice.id.NodeID && rec.Kind == record.KindText {
				return true
			}
		}
		return false
	})

	// Alice wrote it once, so her clock says seq 1. If the record bounced
	// back and was stored again, or relayed onward in a loop, the record
	// count would grow.
	time.Sleep(500 * time.Millisecond)
	records, err := alice.log.Records(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("alice has %d records, want 1", len(records))
	}
}
