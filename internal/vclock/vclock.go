// Package vclock implements the vector clock used to work out what a node is
// missing.
//
// A vector clock maps each node id to the highest sequence number this node
// holds from it. Comparing two clocks gives the exact set of records that
// need to travel in each direction, without any guessing about what the
// other side has seen.
package vclock

import (
	"encoding/binary"
	"fmt"
	"sort"
)

// Clock maps a node id to the highest sequence number held from it.
type Clock map[string]uint64

// New returns an empty clock.
func New() Clock { return Clock{} }

// Set records the highest sequence number held from a node.
func (c Clock) Set(origin string, seq uint64) {
	if seq == 0 {
		return
	}
	if c[origin] < seq {
		c[origin] = seq
	}
}

// Get returns the highest sequence number held from a node.
func (c Clock) Get(origin string) uint64 { return c[origin] }

// Merge takes the higher of each entry.
//
// It is safe to call on a nil clock.
func (c Clock) Merge(other Clock) {
	for origin, seq := range other {
		c.Set(origin, seq)
	}
}

// Observe records a record's id in the clock.
func (c Clock) Observe(origin string, seq uint64) {
	c.Set(origin, seq)
}

// Missing lists the records that the other clock has and this one does not.
//
// The result is grouped by origin so that the caller can ask for whole
// ranges. A range is inclusive: from lo to hi.
type Range struct {
	// Origin is the node the records came from.
	Origin string
	// From is the first sequence number that is missing.
	From uint64
	// To is the last sequence number that is missing.
	To uint64
}

// Count returns how many records the ranges hold.
func Count(ranges []Range) uint64 {
	var n uint64
	for _, r := range ranges {
		n += r.To - r.From + 1
	}
	return n
}

// Missing returns the ranges this clock has and the other one needs.
//
// The other clock is what the peer holds; this clock is what this node
// holds. The result is the records the peer is missing.
func (c Clock) Missing(other Clock) []Range {
	var ranges []Range
	for origin, theirMax := range other {
		ourMax := c[origin]
		if theirMax > ourMax {
			ranges = append(ranges, Range{Origin: origin, From: ourMax + 1, To: theirMax})
		}
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].Origin < ranges[j].Origin })
	return ranges
}

// Encode serialises the clock.
//
// The encoding is a sorted list of (origin, seq) pairs, so that two nodes
// that hold the same records produce the same bytes.
func (c Clock) Encode() []byte {
	origins := make([]string, 0, len(c))
	for origin := range c {
		origins = append(origins, origin)
	}
	sort.Strings(origins)

	buf := make([]byte, 0, len(origins)*16)
	for _, origin := range origins {
		buf = append(buf, byte(len(origin)))
		buf = append(buf, origin...)
		buf = binary.BigEndian.AppendUint64(buf, c[origin])
	}
	return buf
}

// Decode reads a clock written by Encode.
//
// A malformed clock yields an error rather than a partial result.
func Decode(data []byte) (Clock, error) {
	c := New()
	for len(data) > 0 {
		n := int(data[0])
		if len(data) < 1+n+8 {
			return nil, fmt.Errorf("vclock: truncated")
		}
		origin := string(data[1 : 1+n])
		seq := binary.BigEndian.Uint64(data[1+n : 1+n+8])
		c.Set(origin, seq)
		data = data[1+n+8:]
	}
	return c, nil
}

// Clone returns a copy of the clock.
func (c Clock) Clone() Clock {
	out := New()
	out.Merge(c)
	return out
}

// Origins returns the node ids in the clock, sorted.
func (c Clock) Origins() []string {
	origins := make([]string, 0, len(c))
	for origin := range c {
		origins = append(origins, origin)
	}
	sort.Strings(origins)
	return origins
}
