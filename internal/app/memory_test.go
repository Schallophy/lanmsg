package app

import "testing"

func TestParseBytes(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		bad  bool
	}{
		{"64MiB", 64 << 20, false},
		{"64mib", 64 << 20, false},
		{"256MB", 256_000_000, false},
		{"1GiB", 1 << 30, false},
		{"512KiB", 512 << 10, false},
		{"1024", 1024, false},
		{" 32 MiB ", 32 << 20, false},
		{"nonsense", 0, true},
		{"", 0, true},
	}
	for _, c := range cases {
		got, err := parseBytes(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("parseBytes(%q) = %d, want an error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseBytes(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("parseBytes(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}
