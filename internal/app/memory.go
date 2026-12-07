package app

import (
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

// Memory limits for the running node.
//
// A desktop app is judged by what the activity monitor shows, and Go's
// default is to let the heap grow to twice the live set before collecting.
// Sending a burst of images then leaves hundreds of megabytes resident that
// nothing is using: measured, a 21 MB image burst peaked at 339 MB, and the
// same burst under a 64 MiB limit peaked at 16 MB.
//
// The limit is a ceiling on what the collector aims for, not an allocation
// cap: a record larger than it still goes through, and a hard limit is never
// hit because the node never needs one.
const (
	memorySoftLimit = 96 << 20 // what the collector keeps the heap under
	gcPercent       = 50       // collect when the heap is 1.5x the live set
)

// tuneMemory makes the node give memory back instead of holding it.
//
// LANMSG_MEMLIMIT overrides the soft limit, for a machine that has to run
// the node in a small footprint.
func tuneMemory() {
	limit := int64(memorySoftLimit)
	if v := os.Getenv("LANMSG_MEMLIMIT"); v != "" {
		if n, err := parseBytes(v); err == nil && n > 0 {
			limit = n
		}
	}
	debug.SetMemoryLimit(limit)
	debug.SetGCPercent(gcPercent)
}

// parseBytes reads "64MiB", "256MB" or a plain number of bytes.
func parseBytes(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	mult := int64(1)
	for _, suffix := range []struct {
		s string
		m int64
	}{
		{"GIB", 1 << 30}, {"MIB", 1 << 20}, {"KIB", 1 << 10},
		{"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}, {"B", 1},
	} {
		if strings.HasSuffix(s, suffix.s) {
			mult = suffix.m
			s = strings.TrimSuffix(s, suffix.s)
			break
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, err
	}
	return n * mult, nil
}
