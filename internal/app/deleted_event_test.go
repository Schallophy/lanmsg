package app

import (
	"context"
	"testing"
	"time"

	"lanmsg/internal/secret"
)

// TestDeletingTellsTheWindowTheRecordIsGone checks the event the window
// needs to drop a message.
//
// A deleted message leaves nothing on screen. The window cannot work that
// out on its own: it only knows what it was told, so the app has to say
// which records went away.
func TestDeletingTellsTheWindowTheRecordIsGone(t *testing.T) {
	sec, _ := secret.New()
	a, _ := newNodeWithSecret(t, sec)

	if err := a.SendText("to be deleted", nil); err != nil {
		t.Fatal(err)
	}
	views, _ := a.Records(10)
	id, ok := parseID(views[0].ID)
	if !ok {
		t.Fatalf("the id %q does not parse", views[0].ID)
	}

	// Drain whatever is already queued, so the next event is the one the
	// delete produced.
	for {
		select {
		case <-a.Events():
		default:
			goto drained
		}
	}
drained:

	if err := a.DeleteRecord(id); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-a.Events():
			if ev.Type != EventDeleted {
				continue
			}
			if ev.Gone == nil {
				t.Fatal("the deletion event names no records")
			}
			if ev.Gone.Origin != id.Origin || ev.Gone.From != id.Seq || ev.Gone.To != id.Seq {
				t.Fatalf("the event names %+v, want %s:%d", *ev.Gone, id.Origin, id.Seq)
			}
			return
		case <-deadline:
			t.Fatal("no deletion event reached the window")
		}
	}
}

// TestARemoteDeletionTellsTheWindowToo checks the same for a record deleted
// on another node.
//
// The window holds the message already, so the event that drops it has to
// come from the tombstone that arrives, not from a refresh.
func TestARemoteDeletionTellsTheWindowToo(t *testing.T) {
	ctx := context.Background()
	sec, _ := secret.New()
	alice, aliceStore := newNodeWithSecret(t, sec)
	bob, _ := newNodeWithSecret(t, sec)
	connect(t, alice, bob, sec)
	time.Sleep(500 * time.Millisecond)

	if err := alice.SendText("to be deleted", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, func() bool {
		r, _ := bob.Records(100)
		return len(r) >= 1
	})

	// Bob now holds the message. Clear his queue so the deletion event is
	// the next one he sees.
	for {
		select {
		case <-bob.Events():
		default:
			goto drained
		}
	}
drained:

	recs, _ := aliceStore.Records(ctx, 100)
	if err := alice.DeleteRecord(recs[0].ID); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(15 * time.Second)
	for {
		select {
		case ev := <-bob.Events():
			if ev.Type != EventDeleted {
				continue
			}
			if ev.Gone == nil || ev.Gone.Origin != recs[0].ID.Origin || ev.Gone.From != recs[0].ID.Seq {
				t.Fatalf("the event names %+v, want %s", ev.Gone, recs[0].ID)
			}
			return
		case <-deadline:
			t.Fatal("the deletion never reached the other window")
		}
	}
}
