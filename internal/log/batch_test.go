package log

import (
	"context"
	"testing"

	"lanmsg/internal/record"
)

// TestARunOfDeletionsBecomesOneTombstone checks the batching.
//
// Deleting ten messages in a row used to leave ten tombstones, each about
// 350 bytes. They are now collected for a moment and merged, so the run
// leaves one tombstone covering the whole span.
func TestARunOfDeletionsBecomesOneTombstone(t *testing.T) {
	ctx := context.Background()
	svc, _, id := newLog(t, []byte("a shared secret long enough for this"))

	// Ten messages, written back to back so their sequence numbers run.
	var ids []record.ID
	for i := 0; i < 10; i++ {
		r, err := svc.Write(ctx, record.KindText, []byte("x"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}

	// Delete them all in a row, the way a person clicking through a list
	// would.
	for _, id := range ids {
		if err := svc.Delete(ctx, record.Target{Origin: id.Origin, From: id.Seq, To: id.Seq}); err != nil {
			t.Fatal(err)
		}
	}
	// Wait for the batch to close.
	svc.FlushDeletes(ctx)

	records, err := svc.Records(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	var tombs []record.Target
	for _, r := range records {
		if r.Kind != record.KindDelete {
			continue
		}
		if tg, ok := r.DeleteTarget(); ok {
			tombs = append(tombs, tg)
		}
	}
	if len(tombs) != 1 {
		t.Fatalf("%d tombstones for a run of 10 deletions, want 1: %v", len(tombs), tombs)
	}
	if tombs[0].Origin != id.NodeID {
		t.Errorf("tombstone names %q", tombs[0].Origin)
	}
	if got := tombs[0].Count(); got != 10 {
		t.Errorf("the tombstone covers %d records, want 10", got)
	}

	// Every message is gone.
	for _, r := range records {
		if r.Kind == record.KindText && !r.Deleted {
			t.Errorf("record %s survived", r.ID)
		}
	}
}

// TestDeletionsThatAreNotAdjacentStaySeparate checks that merging does not
// swallow the messages in between.
func TestDeletionsThatAreNotAdjacentStaySeparate(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newLog(t, []byte("a shared secret long enough for this"))

	var ids []record.ID
	for i := 0; i < 5; i++ {
		r, err := svc.Write(ctx, record.KindText, []byte("x"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}

	// Delete the first and the last, leaving 2..4 alone.
	for _, id := range []record.ID{ids[0], ids[4]} {
		if err := svc.Delete(ctx, record.Target{Origin: id.Origin, From: id.Seq, To: id.Seq}); err != nil {
			t.Fatal(err)
		}
	}
	svc.FlushDeletes(ctx)

	records, _ := svc.Records(ctx, 100)
	var tombs int
	var live int
	for _, r := range records {
		switch {
		case r.Kind == record.KindDelete:
			tombs++
		case r.Kind == record.KindText && !r.Deleted:
			live++
		}
	}
	if tombs != 2 {
		t.Errorf("%d tombstones, want 2", tombs)
	}
	if live != 3 {
		t.Errorf("%d live records, want 3", live)
	}
}
