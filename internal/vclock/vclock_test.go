package vclock

import (
	"bytes"
	"testing"
)

func TestMissing(t *testing.T) {
	mine := New()
	mine.Set("a", 5)
	mine.Set("b", 2)

	theirs := New()
	theirs.Set("a", 8)
	theirs.Set("b", 2)
	theirs.Set("c", 3)

	got := mine.Missing(theirs)
	if len(got) != 2 {
		t.Fatalf("ranges = %d, want 2: %v", len(got), got)
	}
	// Sorted by origin.
	if got[0].Origin != "a" || got[0].From != 6 || got[0].To != 8 {
		t.Errorf("range 0 = %+v", got[0])
	}
	if got[1].Origin != "c" || got[1].From != 1 || got[1].To != 3 {
		t.Errorf("range 1 = %+v", got[1])
	}
}

func TestMissingWhenNothingIsNeeded(t *testing.T) {
	c := New()
	c.Set("a", 5)
	if got := c.Missing(c); len(got) != 0 {
		t.Fatalf("ranges = %v, want none", got)
	}
}

func TestMissingWhenWeAreAhead(t *testing.T) {
	mine := New()
	mine.Set("a", 10)

	theirs := New()
	theirs.Set("a", 3)

	if got := mine.Missing(theirs); len(got) != 0 {
		t.Fatalf("ranges = %v, want none", got)
	}
}

func TestCount(t *testing.T) {
	ranges := []Range{
		{Origin: "a", From: 1, To: 10},
		{Origin: "b", From: 5, To: 5},
	}
	if got := Count(ranges); got != 11 {
		t.Fatalf("count = %d, want 11", got)
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	c := New()
	c.Set("node-a", 10)
	c.Set("node-b", 3)
	c.Set("node-c", 99)

	decoded, err := Decode(c.Encode())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded) != len(c) {
		t.Fatalf("size = %d, want %d", len(decoded), len(c))
	}
	for origin, seq := range c {
		if decoded.Get(origin) != seq {
			t.Errorf("%s = %d, want %d", origin, decoded.Get(origin), seq)
		}
	}
}

func TestEncodeIsStable(t *testing.T) {
	// Two clocks with the same contents must encode the same way, so that
	// they can be compared.
	a := New()
	a.Set("x", 1)
	a.Set("y", 2)

	b := New()
	b.Set("y", 2)
	b.Set("x", 1)

	if !bytes.Equal(a.Encode(), b.Encode()) {
		t.Fatal("the same clock encoded differently")
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	for _, in := range [][]byte{
		{0x05, 'a'},      // origin length but no data
		{0xff, 'a', 'b'}, // origin longer than the data
		{0x01, 'a'},      // no sequence
	} {
		if _, err := Decode(in); err == nil {
			t.Errorf("garbage %v was accepted", in)
		}
	}
}

func TestDecodeEmpty(t *testing.T) {
	c, err := Decode(nil)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(c) != 0 {
		t.Fatalf("size = %d, want 0", len(c))
	}
}

func TestClone(t *testing.T) {
	c := New()
	c.Set("a", 1)
	clone := c.Clone()
	clone.Set("a", 99)
	clone.Set("b", 1)

	if c.Get("a") != 1 {
		t.Error("the original changed")
	}
	if c.Get("b") != 0 {
		t.Error("the original gained an entry")
	}
}

func TestOriginsAreSorted(t *testing.T) {
	c := New()
	c.Set("z", 1)
	c.Set("a", 1)
	c.Set("m", 1)
	got := c.Origins()
	if len(got) != 3 || got[0] != "a" || got[1] != "m" || got[2] != "z" {
		t.Fatalf("origins = %v", got)
	}
}
