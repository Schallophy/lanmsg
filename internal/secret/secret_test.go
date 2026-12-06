package secret

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestSecretRoundTrip(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	code := s.InviteCode()
	got, err := ParseInviteCode(code)
	if err != nil {
		t.Fatalf("ParseInviteCode(%q): %v", code, err)
	}
	if got.Fingerprint() != s.Fingerprint() {
		t.Fatalf("fingerprint mismatch: %s vs %s", got.Fingerprint(), s.Fingerprint())
	}
}

func TestParseInviteCodeRejectsGarbage(t *testing.T) {
	for _, in := range []string{"", "nope", "LM1.aaa", "LM2.aaa.bbb", "LM1.!!!.ccc"} {
		if _, err := ParseInviteCode(in); err == nil {
			t.Fatalf("expected error for %q", in)
		}
	}
}

func TestProofVerifies(t *testing.T) {
	s, _ := New()
	other, _ := New()
	nonce, _ := Nonce()
	if err := s.VerifyProof(nonce, s.Proof(nonce)); err != nil {
		t.Fatalf("valid proof rejected: %v", err)
	}
	if err := other.VerifyProof(nonce, s.Proof(nonce)); err == nil {
		t.Fatal("proof from a different secret accepted")
	}
}

func TestDeriveKeyIsPurposeSeparated(t *testing.T) {
	s, _ := New()
	a, err := s.DeriveKey("stream-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.DeriveKey("stream-b")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("different purposes derived the same key")
	}
	c, _ := s.DeriveKey("stream-a")
	if !bytes.Equal(a, c) {
		t.Fatal("derivation is not deterministic")
	}
}

func TestSecretJSONDoesNotLeak(t *testing.T) {
	s, _ := New()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, s.raw[:]) {
		t.Fatal("raw secret leaked into JSON")
	}
}
