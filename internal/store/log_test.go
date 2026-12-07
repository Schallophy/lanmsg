package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"lanmsg/internal/record"
	"lanmsg/internal/vclock"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenAt(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func makeRecord(origin string, seq uint64, lamport uint64, body string) record.Record {
	return record.Record{
		ID:      record.ID{Origin: origin, Seq: seq},
		Lamport: lamport,
		Kind:    record.KindText,
		Body:    []byte(body),
	}
}

func TestPutRecordIsIdempotent(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	r := makeRecord("node-a", 1, 1, "hello")

	added, err := s.PutRecord(ctx, r)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if !added {
		t.Fatal("the record was not added")
	}

	added, err = s.PutRecord(ctx, r)
	if err != nil {
		t.Fatalf("put again: %v", err)
	}
	if added {
		t.Fatal("the same record was added twice")
	}

	records, err := s.Records(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
}

func TestRecordsComeBackInGlobalOrder(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	// Written out of order, and from two nodes.
	s.PutRecord(ctx, makeRecord("node-b", 1, 5, "b1"))
	s.PutRecord(ctx, makeRecord("node-a", 1, 1, "a1"))
	s.PutRecord(ctx, makeRecord("node-a", 2, 5, "a2"))

	records, err := s.Records(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"node-a:1", "node-a:2", "node-b:1"}
	if len(records) != len(want) {
		t.Fatalf("records = %d, want %d", len(records), len(want))
	}
	for i, r := range records {
		if r.ID.String() != want[i] {
			t.Fatalf("position %d = %s, want %s", i, r.ID.String(), want[i])
		}
	}
}

func TestDeleteRemovesContentButKeepsTheRow(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	r := makeRecord("node-a", 1, 1, "secret")
	s.PutRecord(ctx, r)

	if err := s.DeleteRecord(ctx, r.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// The record is still there, so the log keeps its place.
	records, err := s.Records(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	if len(records[0].Body) != 0 {
		t.Fatalf("the content survived: %q", records[0].Body)
	}

	deleted, err := s.IsDeleted(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !deleted {
		t.Fatal("the record is not marked as deleted")
	}
}

func TestAttachmentsAreSharedByContent(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	data := []byte("the same image")
	r1 := makeRecord("node-a", 1, 1, "one")
	r2 := makeRecord("node-b", 1, 1, "two")
	s.PutRecord(ctx, r1)
	s.PutRecord(ctx, r2)

	att := record.Attachment{Name: "shot.png", MIME: "image/png", Size: int64(len(data))}
	if err := s.PutAttachment(ctx, r1, att, data); err != nil {
		t.Fatalf("put attachment: %v", err)
	}
	if err := s.PutAttachment(ctx, r2, att, data); err != nil {
		t.Fatalf("put attachment again: %v", err)
	}

	// One file on disk, even though two records refer to it.
	dir := s.AttachmentsDir()
	var files []string
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if len(files) != 1 {
		t.Fatalf("files = %d, want 1: %v", len(files), files)
	}

	// Deleting one record leaves the other one's copy alone.
	if err := s.DeleteRecord(ctx, r1.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	got, err := s.AttachmentBytes(ctx, record.HashOf(data))
	if err != nil {
		t.Fatalf("the attachment was freed too early: %v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("content = %q", got)
	}
}

func TestAttachmentIsFreedWhenNothingRefersToIt(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	data := []byte("only used once")
	r := makeRecord("node-a", 1, 1, "one")
	s.PutRecord(ctx, r)

	att := record.Attachment{Name: "a.txt", MIME: "text/plain", Size: int64(len(data))}
	s.PutAttachment(ctx, r, att, data)

	if err := s.DeleteRecord(ctx, r.ID); err != nil {
		t.Fatal(err)
	}

	// The bytes go with the record: nothing else refers to them, so a
	// deletion gives the space back straight away.
	orphans, err := s.OrphanedAttachments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(orphans) != 0 {
		t.Fatalf("orphans = %d, want 0: the bytes should already be gone", len(orphans))
	}
	n, err := s.CountAttachments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d attachments remain", n)
	}
	if _, err := s.AttachmentBytes(ctx, att.Hash); err == nil {
		t.Error("the attachment bytes are still readable")
	}
}

func TestClockTracksWhatIsHeld(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	s.PutRecord(ctx, makeRecord("node-a", 1, 1, "a"))
	s.PutRecord(ctx, makeRecord("node-a", 2, 2, "b"))
	s.PutRecord(ctx, makeRecord("node-b", 1, 3, "c"))

	c, err := s.Clock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c.Get("node-a") != 2 {
		t.Errorf("node-a = %d, want 2", c.Get("node-a"))
	}
	if c.Get("node-b") != 1 {
		t.Errorf("node-b = %d, want 1", c.Get("node-b"))
	}
}

func TestNextSeq(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	seq, err := s.NextSeq(ctx, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if seq != 1 {
		t.Fatalf("seq = %d, want 1", seq)
	}

	s.PutRecord(ctx, makeRecord("node-a", 1, 1, "a"))
	s.PutRecord(ctx, makeRecord("node-a", 2, 2, "b"))

	seq, err = s.NextSeq(ctx, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if seq != 3 {
		t.Fatalf("seq = %d, want 3", seq)
	}
}

func TestMissingIsComputedFromTheClock(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	// Hold two records from node-a.
	s.PutRecord(ctx, makeRecord("node-a", 1, 1, "a"))
	s.PutRecord(ctx, makeRecord("node-a", 2, 2, "b"))

	mine, err := s.Clock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	theirs := vclock.New()
	theirs.Set("node-a", 5)

	missing := mine.Missing(theirs)
	if len(missing) != 1 {
		t.Fatalf("missing = %v", missing)
	}
	if missing[0].From != 3 || missing[0].To != 5 {
		t.Fatalf("range = %+v", missing[0])
	}

	// The records can be fetched for that range.
	got, err := s.RecordsFrom(ctx, "node-a", 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("records = %d, want 0", len(got))
	}
}

func TestRecordsFrom(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	for i := uint64(1); i <= 5; i++ {
		s.PutRecord(ctx, makeRecord("node-a", i, i, "x"))
	}
	got, err := s.RecordsFrom(ctx, "node-a", 2, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("records = %d, want 3", len(got))
	}
	if got[0].ID.Seq != 2 || got[2].ID.Seq != 4 {
		t.Fatalf("range = %d..%d", got[0].ID.Seq, got[2].ID.Seq)
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	v, err := s.GetSetting(ctx, "missing")
	if err != nil {
		t.Fatal(err)
	}
	if v != "" {
		t.Fatalf("value = %q, want empty", v)
	}

	if err := s.SetSetting(ctx, "key", "value"); err != nil {
		t.Fatal(err)
	}
	v, err = s.GetSetting(ctx, "key")
	if err != nil {
		t.Fatal(err)
	}
	if v != "value" {
		t.Fatalf("value = %q", v)
	}
}
