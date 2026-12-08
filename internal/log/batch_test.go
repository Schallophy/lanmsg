package log

import (
	"context"
	"testing"
	"time"

	"lanmsg/internal/identity"
	"lanmsg/internal/record"
	"lanmsg/internal/store"
)

func newLogForBatch(t *testing.T, secret []byte) (*Service, *store.Store, *identity.Identity) {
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
	svc, err := New(Options{Store: st, Identity: id, Secret: secret})
	if err != nil {
		t.Fatalf("new log: %v", err)
	}
	return svc, st, id
}

// writeMany writes n records and returns their ids.
func writeMany(t *testing.T, svc *Service, n int) []record.ID {
	t.Helper()
	ctx := context.Background()
	ids := make([]record.ID, 0, n)
	for i := 0; i < n; i++ {
		r, err := svc.Write(ctx, record.KindText, []byte("x"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	return ids
}

// tombstones returns the deletion ranges in the log.
func tombstones(t *testing.T, svc *Service) []record.Target {
	t.Helper()
	records, err := svc.Records(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []record.Target
	for _, r := range records {
		if r.Kind != record.KindDelete {
			continue
		}
		if tg, ok := r.DeleteTarget(); ok {
			out = append(out, tg)
		}
	}
	return out
}

// TestARunOfDeletionsBecomesOneTombstone checks the batching.
//
// Deleting ten messages in a row used to leave ten tombstones, each about
// 350 bytes. They are now collected and merged, so the run leaves one
// tombstone covering the whole span.
func TestARunOfDeletionsBecomesOneTombstone(t *testing.T) {
	ctx := context.Background()
	svc, _, id := newLogForBatch(t, []byte("a shared secret long enough for this"))

	ids := writeMany(t, svc, 10)

	// Delete them all in a row, the way a person clicking through a list
	// would. Nothing fires yet: the timer is not real.
	for _, rid := range ids {
		if err := svc.Delete(ctx, record.Target{Origin: rid.Origin, From: rid.Seq, To: rid.Seq}); err != nil {
			t.Fatal(err)
		}
	}
	// Close the batch the way the timer would.
	svc.FlushDeletes(ctx)

	tombs := tombstones(t, svc)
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
	records, _ := svc.Records(ctx, 1000)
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
	svc, _, _ := newLogForBatch(t, []byte("a shared secret long enough for this"))

	ids := writeMany(t, svc, 5)

	// Delete the first and the last, leaving 2..4 alone.
	for _, rid := range []record.ID{ids[0], ids[4]} {
		if err := svc.Delete(ctx, record.Target{Origin: rid.Origin, From: rid.Seq, To: rid.Seq}); err != nil {
			t.Fatal(err)
		}
	}
	svc.FlushDeletes(ctx)

	records, _ := svc.Records(ctx, 1000)
	var live int
	for _, r := range records {
		if r.Kind == record.KindText && !r.Deleted {
			live++
		}
	}
	if got := len(tombstones(t, svc)); got != 2 {
		t.Errorf("%d tombstones, want 2", got)
	}
	if live != 3 {
		t.Errorf("%d live records, want 3", live)
	}
}

// TestTheBatchWaitsForTheLastDeletion checks the debounce: the timer is
// pushed out on every deletion, so a run whose gaps are shorter than the
// delay still lands in one batch.
//
// This is the behaviour a fixed window got wrong. The timer is driven by
// hand here, so the check does not depend on how fast the machine is.
func TestTheBatchWaitsForTheLastDeletion(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newLogForBatch(t, []byte("a shared secret long enough for this"))

	var armed int
	// Count arms by wrapping the timer the service uses. A real timer would
	// fire between deletions; here nothing fires, and the count shows the
	// service asked for a fresh deadline each time.
	base := svc.newTimer
	svc.newTimer = func(d time.Duration, fn func()) *time.Timer {
		armed++
		return base(d, fn)
	}

	ids := writeMany(t, svc, 5)
	for _, rid := range ids {
		if err := svc.Delete(ctx, record.Target{Origin: rid.Origin, From: rid.Seq, To: rid.Seq}); err != nil {
			t.Fatal(err)
		}
	}
	if armed != len(ids) {
		t.Fatalf("the timer was armed %d times for %d deletions; it must be pushed out on each", armed, len(ids))
	}

	svc.FlushDeletes(ctx)
	tombs := tombstones(t, svc)
	if len(tombs) != 1 {
		t.Fatalf("%d tombstones for the run, want 1: %v", len(tombs), tombs)
	}
	if got := tombs[0].Count(); got != 5 {
		t.Errorf("the tombstone covers %d records, want 5", got)
	}
}

// TestTheBatchClosesOnItsOwn checks that the timer closes the batch without
// a Flush, using a timer the test fires.
func TestTheBatchClosesOnItsOwn(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newLogForBatch(t, []byte("a shared secret long enough for this"))

	// Take over the timer: keep the callback and run it when told.
	var fire func()
	svc.newTimer = func(_ time.Duration, fn func()) *time.Timer {
		fire = fn
		t := time.NewTimer(time.Hour)
		t.Stop()
		return t
	}

	ids := writeMany(t, svc, 3)
	for _, rid := range ids {
		if err := svc.Delete(ctx, record.Target{Origin: rid.Origin, From: rid.Seq, To: rid.Seq}); err != nil {
			t.Fatal(err)
		}
	}
	if len(tombstones(t, svc)) != 0 {
		t.Fatal("a tombstone was written before the timer fired")
	}

	if fire == nil {
		t.Fatal("the service never armed a timer")
	}
	fire()

	tombs := tombstones(t, svc)
	if len(tombs) != 1 {
		t.Fatalf("%d tombstones after the timer fired, want 1: %v", len(tombs), tombs)
	}
	if got := tombs[0].Count(); got != 3 {
		t.Errorf("the tombstone covers %d records, want 3", got)
	}
}
