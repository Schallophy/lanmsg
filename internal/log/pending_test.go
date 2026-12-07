package log

import (
	"context"
	"testing"

	"lanmsg/internal/record"
)

// A deletion that arrives before the record it names must still apply when
// the record shows up.
func TestPendingDeleteSurvivesAnInterleavedOrigin(t *testing.T) {
	ctx := context.Background()
	sec := []byte("a shared secret that is long enough")
	alice, _, _ := newLog(t, sec)
	bob, _, _ := newLog(t, sec)

	// Alice writes two records, then deletes both.
	r1, _ := alice.Write(ctx, record.KindText, []byte("one"), nil, nil)
	r2, _ := alice.Write(ctx, record.KindText, []byte("two"), nil, nil)
	t1, _ := alice.WriteTombstone(ctx, record.Target{Origin: r1.ID.Origin, From: r1.ID.Seq, To: r1.ID.Seq})
	t2, _ := alice.WriteTombstone(ctx, record.Target{Origin: r2.ID.Origin, From: r2.ID.Seq, To: r2.ID.Seq})

	// Bob receives, in this order: r1, t1, t2, r2.
	// t2 arrives before r2, so it is held as pending. t1's arrival must not
	// drop it.
	for _, rec := range []record.Record{r1, t1, t2, r2} {
		if _, err := bob.Apply(ctx, rec, nil, nil); err != nil {
			t.Fatalf("apply %s: %v", rec.Kind, err)
		}
	}

	recs, _ := bob.Records(ctx, 10)
	for _, rec := range recs {
		if rec.Kind == record.KindText && len(rec.Body) != 0 {
			t.Errorf("record %s still has content %q", rec.ID, rec.Body)
		}
	}
}

// A tombstone that names a range must not leave a hole behind when the range
// arrives with a gap in it.
func TestARangeDeleteCoversRecordsThatArriveLater(t *testing.T) {
	ctx := context.Background()
	sec := []byte("a shared secret that is long enough")
	alice, _, _ := newLog(t, sec)
	bob, _, _ := newLog(t, sec)

	r1, _ := alice.Write(ctx, record.KindText, []byte("one"), nil, nil)
	r2, _ := alice.Write(ctx, record.KindText, []byte("two"), nil, nil)
	r3, _ := alice.Write(ctx, record.KindText, []byte("three"), nil, nil)
	tomb, _ := alice.WriteTombstone(ctx, record.Target{
		Origin: r1.ID.Origin, From: r1.ID.Seq, To: r3.ID.Seq,
	})

	// Bob gets the ends of the range and the tombstone, but not the middle.
	for _, rec := range []record.Record{r1, r3, tomb} {
		if _, err := bob.Apply(ctx, rec, nil, nil); err != nil {
			t.Fatalf("apply %s: %v", rec.Kind, err)
		}
	}

	// The middle turns up last. It must not survive.
	if _, err := bob.Apply(ctx, r2, nil, nil); err != nil {
		t.Fatal(err)
	}

	recs, _ := bob.Records(ctx, 10)
	for _, rec := range recs {
		if rec.Kind == record.KindText && len(rec.Body) != 0 {
			t.Errorf("record %s still has content %q", rec.ID, rec.Body)
		}
	}
}
