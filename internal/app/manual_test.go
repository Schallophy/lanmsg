package app

import "testing"

// TestNormalizeAddress checks what a user types becomes a dial address.
func TestNormalizeAddress(t *testing.T) {
	cases := []struct {
		in   string
		want string
		bad  bool
	}{
		// A bare host gets the default port.
		{in: "192.168.1.5", want: "192.168.1.5:51999"},
		{in: "macbook.local", want: "macbook.local:51999"},
		{in: "  10.0.0.7  ", want: "10.0.0.7:51999"},

		// An explicit port is kept.
		{in: "192.168.1.5:6000", want: "192.168.1.5:6000"},
		{in: "macbook.local:6000", want: "macbook.local:6000"},

		// A bare IPv6 address is bracketed.
		{in: "fe80::1", want: "[fe80::1]:51999"},
		{in: "[fe80::1]:6000", want: "[fe80::1]:6000"},

		// A trailing colon is tolerated.
		{in: "10.0.0.7:", want: "10.0.0.7:51999"},

		// Mistakes are named.
		{in: "", bad: true},
		{in: "   ", bad: true},
		{in: "host:notaport", bad: true},
		{in: ":6000", bad: true},
	}
	for _, c := range cases {
		got, err := normalizeAddress(c.in, DefaultPort)
		if c.bad {
			if err == nil {
				t.Errorf("normalizeAddress(%q) = %q, want an error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("normalizeAddress(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("normalizeAddress(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
