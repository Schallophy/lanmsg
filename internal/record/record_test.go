package record

import (
	"testing"

	"lanmsg/internal/identity"
)

func TestRecordIDOrdering(t *testing.T) {
	a := ID{Origin: "aaa", Seq: 1}
	b := ID{Origin: "bbb", Seq: 1}
	c := ID{Origin: "aaa", Seq: 2}

	if !a.Less(b) {
		t.Error("aaa:1 should sort before bbb:1")
	}
	if !a.Less(c) {
		t.Error("aaa:1 should sort before aaa:2")
	}
	if b.Less(a) {
		t.Error("bbb:1 should not sort before aaa:1")
	}
	if a.Compare(a) != 0 {
		t.Error("an id should equal itself")
	}
}

func TestSortUsesLamportThenID(t *testing.T) {
	records := []Record{
		{ID: ID{Origin: "zzz", Seq: 1}, Lamport: 5},
		{ID: ID{Origin: "aaa", Seq: 9}, Lamport: 5},
		{ID: ID{Origin: "mmm", Seq: 3}, Lamport: 1},
		{ID: ID{Origin: "bbb", Seq: 1}, Lamport: 5},
	}
	Sort(records)

	want := []string{"mmm:3", "aaa:9", "bbb:1", "zzz:1"}
	for i, r := range records {
		if r.ID.String() != want[i] {
			t.Fatalf("position %d = %s, want %s", i, r.ID.String(), want[i])
		}
	}
}

func TestSigningBytesChangeWithEveryField(t *testing.T) {
	base := Record{
		ID:      ID{Origin: "node", Seq: 1},
		Lamport: 7,
		Author:  []byte{1, 2, 3},
		Kind:    KindText,
		Body:    []byte("hello"),
		At:      1000,
		ReplyTo: &ID{Origin: "other", Seq: 3},
	}

	sig := base.SigningBytes()

	// Each field must change the signed bytes.
	mutations := []func(r *Record){
		func(r *Record) { r.ID.Seq = 2 },
		func(r *Record) { r.Lamport = 8 },
		func(r *Record) { r.Author = []byte{9} },
		func(r *Record) { r.Kind = KindFile },
		func(r *Record) { r.Body = []byte("changed") },
		func(r *Record) { r.At = 2000 },
		func(r *Record) { r.ReplyTo = &ID{Origin: "other", Seq: 4} },
		func(r *Record) { r.ReplyTo = nil },
	}
	for i, mutate := range mutations {
		changed := base
		mutate(&changed)
		if string(changed.SigningBytes()) == string(sig) {
			t.Errorf("mutation %d did not change the signed bytes", i)
		}
	}
}

func TestSignatureRoundTrip(t *testing.T) {
	id, err := identity.New()
	if err != nil {
		t.Fatal(err)
	}
	r := Record{
		ID:      ID{Origin: id.NodeID, Seq: 1},
		Lamport: 1,
		Author:  id.Public,
		Kind:    KindText,
		Body:    []byte("secret"),
	}
	r.Signature = id.Sign(r.SigningBytes())

	if err := identity.Verify(r.Author, r.SigningBytes(), r.Signature); err != nil {
		t.Fatalf("the signature does not verify: %v", err)
	}

	// A tampered body must not verify.
	r.Body = []byte("tampered")
	if err := identity.Verify(r.Author, r.SigningBytes(), r.Signature); err == nil {
		t.Fatal("a tampered record verified")
	}
}

func TestDeleteTargetRoundTrip(t *testing.T) {
	target := ID{Origin: "node-abc", Seq: 42}
	r := Record{Kind: KindDelete, Body: EncodeTarget(target)}

	got, ok := r.DeleteTarget()
	if !ok {
		t.Fatal("the delete target was not found")
	}
	if got != target {
		t.Fatalf("target = %v, want %v", got, target)
	}

	// A record that is not a tombstone has no target.
	plain := Record{Kind: KindText, Body: []byte("hello")}
	if _, ok := plain.DeleteTarget(); ok {
		t.Fatal("a text record reported a delete target")
	}
}

func TestKindValidation(t *testing.T) {
	for _, k := range []Kind{KindText, KindImage, KindFile, KindDelete, KindRestore} {
		if !k.Valid() {
			t.Errorf("%s should be valid", k)
		}
	}
	if Kind("nonsense").Valid() {
		t.Error("an unknown kind should not be valid")
	}
}
