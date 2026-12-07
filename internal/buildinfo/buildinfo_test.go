package buildinfo

import "testing"

func TestString(t *testing.T) {
	origV, origC := Version, Commit
	defer func() { Version, Commit = origV, origC }()

	Version, Commit = "dev", ""
	if got := String(); got != "dev" {
		t.Errorf("String() = %q, want dev", got)
	}

	Version, Commit = "v0.1.0", "abcdef1234567890"
	if got := String(); got != "v0.1.0 (abcdef1)" {
		t.Errorf("String() = %q", got)
	}

	// A short commit is not truncated further.
	Version, Commit = "v0.1.0", "abc"
	if got := String(); got != "v0.1.0 (abc)" {
		t.Errorf("String() = %q", got)
	}
}
