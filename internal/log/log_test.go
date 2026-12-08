package log

import (
	"context"
	"testing"

	"lanmsg/internal/identity"
	"lanmsg/internal/record"
	"lanmsg/internal/store"
)

func newLog(t *testing.T, secret []byte) (*Service, *store.Store, *identity.Identity) {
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

func TestWriteAssignsSequenceAndSigns(t *testing.T) {
	svc, _, id := newLog(t, []byte("a shared secret"))
	ctx := context.Background()

	r, err := svc.Write(ctx, record.KindText, []byte("hello"), nil, nil)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if r.ID.Origin != id.NodeID {
		t.Errorf("origin = %s, want %s", r.ID.Origin, id.NodeID)
	}
	if r.ID.Seq != 1 {
		t.Errorf("seq = %d, want 1", r.ID.Seq)
	}
	if len(r.Signature) == 0 {
		t.Error("the record was not signed")
	}
	if err := identity.Verify(r.Author, r.SigningBytes(), r.Signature); err != nil {
		t.Errorf("the signature does not verify: %v", err)
	}
}

func TestWriteEncryptsTheBody(t *testing.T) {
	secret := []byte("a shared secret")
	svc, _, _ := newLog(t, secret)
	ctx := context.Background()

	r, err := svc.Write(ctx, record.KindText, []byte("plain text"), nil, nil)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if string(r.Body) == "plain text" {
		t.Fatal("the body was stored in the clear")
	}

	plain, err := DecryptBody(secret, r.Body)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if string(plain) != "plain text" {
		t.Fatalf("decrypted = %q", plain)
	}
}

func TestWriteWithoutASecretKeepsTheBody(t *testing.T) {
	svc, _, _ := newLog(t, nil)
	ctx := context.Background()

	r, err := svc.Write(ctx, record.KindText, []byte("plain"), nil, nil)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if string(r.Body) != "plain" {
		t.Fatalf("body = %q", r.Body)
	}
}

func TestSequenceNumbersIncrease(t *testing.T) {
	svc, _, _ := newLog(t, nil)
	ctx := context.Background()

	for i := uint64(1); i <= 3; i++ {
		r, err := svc.Write(ctx, record.KindText, []byte("x"), nil, nil)
		if err != nil {
			t.Fatalf("write: %v", err)
		}
		if r.ID.Seq != i {
			t.Fatalf("seq = %d, want %d", r.ID.Seq, i)
		}
	}
}

func TestTombstoneRemovesTheContent(t *testing.T) {
	svc, st, _ := newLog(t, nil)
	ctx := context.Background()

	r, err := svc.Write(ctx, record.KindText, []byte("secret"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	tomb, err := svc.WriteTombstone(ctx, record.Target{Origin: r.ID.Origin, From: r.ID.Seq, To: r.ID.Seq})
	if err != nil {
		t.Fatalf("tombstone: %v", err)
	}
	if tomb.Kind != record.KindDelete {
		t.Fatalf("kind = %s", tomb.Kind)
	}

	// The record is gone, but the tombstone is in the log.
	records, err := svc.Records(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	for _, got := range records {
		if got.ID == r.ID && len(got.Body) != 0 {
			t.Fatalf("the content survived: %q", got.Body)
		}
	}

	// The tombstone names the record it removes.
	target, ok := tomb.DeleteTarget()
	if !ok {
		t.Fatal("the tombstone has no target")
	}
	if !target.Contains(r.ID) {
		t.Fatalf("the target %v does not cover %v", target, r.ID)
	}
	_ = st
}

func TestTombstoneIsNotEncrypted(t *testing.T) {
	// Every node has to be able to read a tombstone, even before it has the
	// secret.
	svc, _, _ := newLog(t, []byte("secret"))
	ctx := context.Background()

	tomb, err := svc.WriteTombstone(ctx, record.Target{Origin: "n", From: 1, To: 2})
	if err != nil {
		t.Fatal(err)
	}
	target, ok := tomb.DeleteTarget()
	if !ok {
		t.Fatal("the tombstone could not be read")
	}
	if target.Origin != "n" || target.From != 1 || target.To != 2 {
		t.Fatalf("target = %+v", target)
	}
}

func TestDeletionThatArrivesEarlyIsHeld(t *testing.T) {
	svc, _, _ := newLog(t, nil)
	ctx := context.Background()

	// A tombstone for a record that has not arrived.
	tomb := record.Record{
		ID:      record.ID{Origin: "other", Seq: 5},
		Lamport: 10,
		Kind:    record.KindDelete,
		Body:    record.EncodeTarget(record.Target{Origin: "other", From: 5, To: 5}),
	}
	if _, err := svc.Apply(ctx, tomb, nil, nil); err != nil {
		t.Fatalf("apply: %v", err)
	}

	// Now the record arrives.
	content := record.Record{
		ID:      record.ID{Origin: "other", Seq: 5},
		Lamport: 11,
		Kind:    record.KindText,
		Body:    []byte("late"),
	}
	if _, err := svc.Apply(ctx, content, nil, nil); err != nil {
		t.Fatalf("apply: %v", err)
	}

	// The content must be gone.
	deleted, err := svc.store.IsDeleted(ctx, content.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !deleted {
		t.Fatal("the content was not removed when the record arrived")
	}
}

func TestApplyRejectsABadSignature(t *testing.T) {
	svc, _, _ := newLog(t, nil)
	ctx := context.Background()

	bad := record.Record{
		ID:      record.ID{Origin: "other", Seq: 1},
		Lamport: 1,
		Kind:    record.KindText,
		Body:    []byte("forged"),
		Author:  make([]byte, 32),
	}
	if _, err := svc.Apply(ctx, bad, nil, nil); err == nil {
		t.Fatal("a record with a bad signature was accepted")
	}
}

func TestApplyVerifiesTheSignature(t *testing.T) {
	other, err := identity.New()
	if err != nil {
		t.Fatal(err)
	}
	svc, _, _ := newLog(t, nil)
	ctx := context.Background()

	r := record.Record{
		ID:      record.ID{Origin: other.NodeID, Seq: 1},
		Lamport: 1,
		Kind:    record.KindText,
		Body:    []byte("signed"),
		Author:  other.Public,
	}
	r.Signature = other.Sign(r.SigningBytes())

	if _, err := svc.Apply(ctx, r, nil, nil); err != nil {
		t.Fatalf("apply: %v", err)
	}
}

func TestLamportClockMovesForward(t *testing.T) {
	svc, _, _ := newLog(t, nil)
	ctx := context.Background()

	svc.Write(ctx, record.KindText, []byte("a"), nil, nil)
	svc.Write(ctx, record.KindText, []byte("b"), nil, nil)
	if svc.Lamport() != 2 {
		t.Fatalf("lamport = %d, want 2", svc.Lamport())
	}

	// A record from another node with a higher clock pushes ours up.
	other, _ := identity.New()
	r := record.Record{
		ID:      record.ID{Origin: other.NodeID, Seq: 1},
		Lamport: 100,
		Kind:    record.KindText,
		Body:    []byte("x"),
		Author:  other.Public,
	}
	r.Signature = other.Sign(r.SigningBytes())
	_, _ = svc.Apply(ctx, r, nil, nil)

	if svc.Lamport() != 100 {
		t.Fatalf("lamport = %d, want 100", svc.Lamport())
	}

	// The next local record continues from there.
	next, _ := svc.Write(ctx, record.KindText, []byte("c"), nil, nil)
	if next.Lamport != 101 {
		t.Fatalf("lamport = %d, want 101", next.Lamport)
	}
}

// newLogWithOld creates a log with a current key and keys from before.
func newLogWithOld(t *testing.T, current []byte, old [][]byte) (*Service, *store.Store, *identity.Identity) {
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
	svc, err := New(Options{Store: st, Identity: id, Secret: current, OldSecrets: old})
	if err != nil {
		t.Fatalf("new log: %v", err)
	}
	return svc, st, id
}
