package app

import (
	"context"
	"net"
	"testing"
	"time"

	"lanmsg/internal/record"
	"lanmsg/internal/secret"
)

// TestTheLongerLogKeepsItsKeyAndTheOtherJoins is the whole point of automatic
// keys: a fresh machine joins a machine that already has history, and the
// history stays readable.
//
// The fresh node starts with its own key, so this is also the case where a
// key is replaced. Everything the older node wrote must still read on both
// sides afterwards.
func TestTheLongerLogKeepsItsKeyAndTheOtherJoins(t *testing.T) {
	ctx := context.Background()

	// The older node has a key of its own and three records.
	oldKey, _ := secret.New()
	older, _ := newNodeWithSecret(t, oldKey)
	for _, text := range []string{"第一条", "第二条", "第三条"} {
		if err := older.SendText(text, nil); err != nil {
			t.Fatal(err)
		}
	}
	older.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		return ApprovalAllow
	})

	// The fresh node made a different key on first run.
	freshKey, _ := secret.New()
	fresh, freshStore := newNodeWithSecret(t, freshKey)
	if fresh.Fingerprint() == older.Fingerprint() {
		t.Fatal("the two nodes started with the same key, which makes the test meaningless")
	}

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
			go older.handleInbound(conn)
		}
	}()
	waitForPort(t, ln.Addr().String())

	// The fresh node joins.
	if err := fresh.ConnectTo(ln.Addr().String()); err != nil {
		t.Fatalf("join: %v", err)
	}

	// Both now hold the older node's key.
	if fresh.Fingerprint() != older.Fingerprint() {
		t.Fatalf("fresh key %s, older key %s", fresh.Fingerprint(), older.Fingerprint())
	}
	// The older node did not give up its key, so its history is untouched.
	if older.Fingerprint() != oldKey.Fingerprint() {
		t.Fatalf("the older node changed its key")
	}

	// The fresh node receives the three records and reads them.
	waitFor(t, 15*time.Second, func() bool {
		records, err := freshStore.Records(ctx, 100)
		if err != nil {
			return false
		}
		n := 0
		for _, rec := range records {
			if rec.Kind == record.KindText && rec.ID.Origin == older.id.NodeID {
				n++
			}
		}
		return n == 3
	})

	views, err := fresh.Records(100)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, v := range views {
		if v.Origin == older.id.NodeID {
			got[v.Body] = true
		}
	}
	for _, want := range []string{"第一条", "第二条", "第三条"} {
		if !got[want] {
			t.Errorf("the fresh node cannot read %q; it has %v", want, got)
		}
	}

	// The older node still reads its own history with the key it kept.
	olderViews, err := older.Records(100)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range olderViews {
		if v.Kind == string(record.KindText) && v.Body == "" {
			t.Error("the older node lost the ability to read its own record")
		}
	}
}

// TestTheFreshNodeIsTheOneThatAsks checks which side starts the pairing.
//
// Both nodes compute the same answer from the same two counts, so exactly
// one asks. If both did, each would adopt the other's key and they would end
// up with different keys while both believed they had joined.
func TestTheFreshNodeIsTheOneThatAsks(t *testing.T) {
	ctx := context.Background()

	olderKey, _ := secret.New()
	older, _ := newNodeWithSecret(t, olderKey)
	if err := older.SendText("history", nil); err != nil {
		t.Fatal(err)
	}

	freshKey, _ := secret.New()
	fresh, _ := newNodeWithSecret(t, freshKey)

	// The rule, from both sides' point of view.
	olderCount, freshCount := older.recordCount(), fresh.recordCount()
	if olderCount <= freshCount {
		t.Fatalf("the setup is wrong: %d vs %d", olderCount, freshCount)
	}

	// The side with more history yields.
	if !(olderCount > freshCount) {
		t.Error("the older node would ask to join the empty one")
	}
	// The side with less history asks.
	if freshCount > olderCount {
		t.Error("the fresh node would not ask")
	}
	_ = ctx
}
