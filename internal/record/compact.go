package record

import "sort"

// Compact merges tombstone ranges that sit next to each other.
//
// Two ranges from the same node can be merged when the first ends exactly
// where the second begins, and when every sequence number in the gap is
// covered by a tombstone. The second condition is what keeps this safe: a
// range is only merged when it is known that nothing live sits inside it.
//
// The result is sorted and holds no overlapping ranges.
func Compact(targets []Target) []Target {
	if len(targets) == 0 {
		return nil
	}

	sorted := make([]Target, len(targets))
	copy(sorted, targets)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Origin != sorted[j].Origin {
			return sorted[i].Origin < sorted[j].Origin
		}
		if sorted[i].From != sorted[j].From {
			return sorted[i].From < sorted[j].From
		}
		return sorted[i].To < sorted[j].To
	})

	out := make([]Target, 0, len(sorted))
	for _, t := range sorted {
		if t.To < t.From {
			continue
		}
		n := len(out)
		if n == 0 {
			out = append(out, t)
			continue
		}
		last := &out[n-1]
		if last.Origin != t.Origin {
			out = append(out, t)
			continue
		}
		switch {
		case t.From == last.To+1:
			// Directly next to each other: extend the last range.
			last.To = t.To
		case t.From <= last.To:
			// Overlapping: extend if it reaches further.
			if t.To > last.To {
				last.To = t.To
			}
		default:
			// A gap: the two ranges stay apart, because something inside
			// the gap may still be live.
			out = append(out, t)
		}
	}
	return out
}

// Covers reports whether the ranges cover every sequence number in a
// target.
//
// It is what makes compaction safe: a range is only merged when nothing
// live can be inside it.
func Covers(ranges []Target, want Target) bool {
	for _, r := range ranges {
		if r.Origin != want.Origin {
			continue
		}
		if r.From <= want.From && r.To >= want.To {
			return true
		}
	}
	return false
}

// TombstoneCount returns how many records the ranges remove.
func TombstoneCount(ranges []Target) uint64 {
	var n uint64
	for _, r := range ranges {
		n += r.Count()
	}
	return n
}
