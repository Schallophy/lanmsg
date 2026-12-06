package discovery

import "testing"

func TestUnescapeDNS(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"plain", "plain"},
		{"", ""},
		// "的" is UTF-8 e7 9a 84.
		{"Schallophy\\231\\154\\132MacBook Neo", "Schallophy的MacBook Neo"},
		{"\\231\\154\\132", "的"},
		// A lone backslash is left alone.
		{"back\\slash", "back\\slash"},
		// An incomplete escape is left alone.
		{"trail\\", "trail\\"},
		{"\\23", "\\23"},
		// A backslash before non-digits is left alone.
		{"\\ab\\cd", "\\ab\\cd"},
		// Mixed.
		{"a\\231b", "a\xe7b"},
	}

	for _, c := range cases {
		if got := unescapeDNS(c.in); got != c.want {
			t.Errorf("unescapeDNS(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestUnescapeDNSHandlesEveryByte(t *testing.T) {
	// Every byte value must survive the round trip.
	for i := 0; i < 256; i++ {
		raw := string([]byte{byte(i)})
		escaped := "\\" + string([]byte{
			'0' + byte(i/100),
			'0' + byte((i/10)%10),
			'0' + byte(i%10),
		})
		if got := unescapeDNS(escaped); got != raw {
			t.Errorf("byte %d: unescapeDNS(%q) = %q, want %q", i, escaped, got, raw)
		}
	}
}
