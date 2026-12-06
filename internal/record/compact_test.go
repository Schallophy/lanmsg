package record

import (
	"testing"
)

func TestTargetBasics(t *testing.T) {
	single := Target{Origin: "n", From: 5, To: 5}
	if !single.Single() {
		t.Error("a target with From == To should be single")
	}
	if single.Count() != 1 {
		t.Errorf("count = %d, want 1", single.Count())
	}

	span := Target{Origin: "n", From: 5, To: 9}
	if span.Single() {
		t.Error("a target with a range should not be single")
	}
	if span.Count() != 5 {
		t.Errorf("count = %d, want 5", span.Count())
	}
	if !span.Contains(ID{Origin: "n", Seq: 7}) {
		t.Error("the target should contain seq 7")
	}
	if span.Contains(ID{Origin: "n", Seq: 10}) {
		t.Error("the target should not contain seq 10")
	}
	if span.Contains(ID{Origin: "other", Seq: 7}) {
		t.Error("the target should not contain another origin")
	}
}

func TestDeleteTargetRoundTrip(t *testing.T) {
	target := Target{Origin: "node-abc", From: 10, To: 20}
	r := Record{Kind: KindDelete, Body: EncodeTarget(target)}

	got, ok := r.DeleteTarget()
	if !ok {
		t.Fatal("the delete target was not found")
	}
	if got != target {
		t.Fatalf("target = %+v, want %+v", got, target)
	}

	plain := Record{Kind: KindText, Body: []byte("hello")}
	if _, ok := plain.DeleteTarget(); ok {
		t.Fatal("a text record reported a delete target")
	}
}

func TestCompactMergesAdjacentRanges(t *testing.T) {
	got := Compact([]Target{
		{Origin: "n", From: 1, To: 3},
		{Origin: "n", From: 4, To: 6},
	})
	if len(got) != 1 {
		t.Fatalf("ranges = %d, want 1: %v", len(got), got)
	}
	if got[0].From != 1 || got[0].To != 6 {
		t.Fatalf("range = %+v", got[0])
	}
}

func TestCompactKeepsGapsApart(t *testing.T) {
	// A gap means something might still be live in it.
	got := Compact([]Target{
		{Origin: "n", From: 1, To: 3},
		{Origin: "n", From: 5, To: 6},
	})
	if len(got) != 2 {
		t.Fatalf("ranges = %d, want 2: %v", len(got), got)
	}
}

func TestCompactMergesOverlaps(t *testing.T) {
	got := Compact([]Target{
		{Origin: "n", From: 1, To: 5},
		{Origin: "n", From: 3, To: 8},
	})
	if len(got) != 1 {
		t.Fatalf("ranges = %d, want 1: %v", len(got), got)
	}
	if got[0].From != 1 || got[0].To != 8 {
		t.Fatalf("range = %+v", got[0])
	}
}

func TestCompactKeepsOriginsApart(t *testing.T) {
	got := Compact([]Target{
		{Origin: "a", From: 1, To: 3},
		{Origin: "b", From: 4, To: 6},
	})
	if len(got) != 2 {
		t.Fatalf("ranges = %d, want 2: %v", len(got), got)
	}
}

func TestCompactSortsFirst(t *testing.T) {
	got := Compact([]Target{
		{Origin: "b", From: 1, To: 2},
		{Origin: "a", From: 1, To: 2},
	})
	if len(got) != 2 {
		t.Fatalf("ranges = %d, want 2", len(got))
	}
	if got[0].Origin != "a" {
		t.Fatalf("the ranges are not sorted: %v", got)
	}
}

func TestCompactMergesAWholeRun(t *testing.T) {
	// A hundred separate tombstones over a contiguous run.
	var in []Target
	for i := uint64(1); i <= 100; i++ {
		in = append(in, Target{Origin: "n", From: i, To: i})
	}
	got := Compact(in)
	if len(got) != 1 {
		t.Fatalf("ranges = %d, want 1", len(got))
	}
	if got[0].Count() != 100 {
		t.Fatalf("count = %d, want 100", got[0].Count())
	}
}

func TestCovers(t *testing.T) {
	ranges := []Target{
		{Origin: "a", From: 1, To: 10},
		{Origin: "b", From: 1, To: 5},
	}
	if !Covers(ranges, Target{Origin: "a", From: 3, To: 7}) {
		t.Error("the range should be covered")
	}
	if Covers(ranges, Target{Origin: "a", From: 5, To: 15}) {
		t.Error("a range reaching past the end should not be covered")
	}
	if Covers(ranges, Target{Origin: "c", From: 1, To: 2}) {
		t.Error("another origin should not be covered")
	}
}

func TestTombstoneCount(t *testing.T) {
	ranges := []Target{
		{Origin: "a", From: 1, To: 10},
		{Origin: "b", From: 5, To: 5},
	}
	if got := TombstoneCount(ranges); got != 11 {
		t.Fatalf("count = %d, want 11", got)
	}
}
