package log

import (
	"context"
	"testing"
	"time"

	"lanmsg/internal/identity"
	"lanmsg/internal/record"
	"lanmsg/internal/store"
)

// TestARunOfDeletionsBecomesOneTombstone checks the batching.
//
// Deleting ten messages in a row used to leave ten tombstones, each about
// 350 bytes. They are now collected for a moment and merged, so the run
// leaves one tombstone covering the whole span.
func TestARunOfDeletionsBecomesOneTombstone(t *testing.T) {
	ctx := context.Background()
	// A long delay keeps the batch open for the whole loop, so the test
	// checks the merging rather than whether the loop beat a 200ms timer.
	// The timer itself is checked separately.
	svc, _, id := newLogWithDelay(t, []byte("a shared secret long enough for this"), time.Hour)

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
	svc, _, _ := newLogWithDelay(t, []byte("a shared secret long enough for this"), time.Hour)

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

// newLogWithDelay is newLog with control over how long a deletion batch is
// held open.
func newLogWithDelay(t *testing.T, secret []byte, delay time.Duration) (*Service, *store.Store, *identity.Identity) {
	t.Helper()
	st, err := store.OpenAt(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	id, err := identity.New()
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	svc, err := New(Options{Store: st, Identity: id, Secret: secret, DeleteBatchDelay: delay})
	if err != nil {
		t.Fatalf("new log: %v", err)
	}
	return svc, st, id
}

// TestTheBatchClosesAfterTheLastDeletion checks the timer itself: a run of
// deletions is written once the deletions stop, without a Flush.
func TestTheBatchClosesAfterTheLastDeletion(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newLogWithDelay(t, []byte("a shared secret long enough for this"), 40*time.Millisecond)

	var ids []record.ID
	for i := 0; i < 3; i++ {
		r, err := svc.Write(ctx, record.KindText, []byte("x"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	for _, id := range ids {
		if err := svc.Delete(ctx, record.Target{Origin: id.Origin, From: id.Seq, To: id.Seq}); err != nil {
			t.Fatal(err)
		}
	}

	// No Flush: the timer has to close the batch on its own.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		records, err := svc.Records(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		var tombs int
		for _, r := range records {
			if r.Kind == record.KindDelete {
				tombs++
			}
		}
		if tombs == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the batch never closed on its own")
}

// TestASlowRunStillMerges checks the debounce: a run whose gaps are shorter
// than the delay still lands in one batch, because each deletion pushes the
// timer out. A fixed window would cut this run in two, which is what made
// the test flaky on a loaded machine.
func TestASlowRunStillMerges(t *testing.T) {
	ctx := context.Background()
	const delay = 120 * time.Millisecond
	svc, _, _ := newLogWithDelay(t, []byte("a shared secret long enough for this"), delay)

	var ids []record.ID
	for i := 0; i < 5; i++ {
		r, err := svc.Write(ctx, record.KindText, []byte("x"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	// Gaps well under the delay, but long enough that a fixed window armed
	// at the first deletion would have fired partway through.
	for _, id := range ids {
		if err := svc.Delete(ctx, record.Target{Origin: id.Origin, From: id.Seq, To: id.Seq}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(delay / 3)
	}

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
		t.Fatalf("%d tombstones for a slow run of 5 deletions, want 1: %v", len(tombs), tombs)
	}
	if got := tombs[0].Count(); got != 5 {
		t.Errorf("the tombstone covers %d records, want 5", got)
	}
}
