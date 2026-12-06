// Package secret implements the shared-secret model used by lanmsg.
//
// Nodes are discovered automatically over mDNS with no pairing step, so the
// only thing standing between a node and the LAN is a shared secret. The
// secret is shared out of band once (via an invite code) and then used to
// derive per-connection keys and to authenticate the handshake.
//
// Threat model: passive sniffing and unauthorised peers are prevented. A
// fully active man-in-the-middle is out of scope; see docs/adr/0004.
package secret

import (
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

// SecretSize is the length in bytes of a raw shared secret.
const SecretSize = 32

// InvitePrefix marks an invite code so it is recognisable when pasted.
const InvitePrefix = "LM1"

// Errors returned by this package.
var (
	ErrInvalidInvite = errors.New("secret: invalid invite code")
	ErrBadProof      = errors.New("secret: handshake proof mismatch")
)

// Secret is a shared symmetric secret held by a node.
type Secret struct {
	raw [SecretSize]byte
}

// New generates a fresh random secret.
func New() (*Secret, error) {
	s := &Secret{}
	if _, err := rand.Read(s.raw[:]); err != nil {
		return nil, fmt.Errorf("secret: read random: %w", err)
	}
	return s, nil
}

// FromBytes builds a secret from exactly SecretSize bytes.
func FromBytes(b []byte) (*Secret, error) {
	if len(b) != SecretSize {
		return nil, fmt.Errorf("secret: want %d bytes, got %d", SecretSize, len(b))
	}
	s := &Secret{}
	copy(s.raw[:], b)
	return s, nil
}

// Bytes returns a copy of the raw secret.
func (s *Secret) Bytes() []byte {
	out := make([]byte, SecretSize)
	copy(out, s.raw[:])
	return out
}

// Fingerprint is a short, human-comparable digest of the secret.
//
// It is safe to display: it lets two people confirm they hold the same
// secret without revealing it.
func (s *Secret) Fingerprint() string {
	sum := sha256.Sum256(s.raw[:])
	return fmt.Sprintf("%x", sum[:4])
}

// InviteCode encodes the secret as a paste-friendly string.
//
// Format: LM1.<base64url(secret)>.<fingerprint>
func (s *Secret) InviteCode() string {
	fp := s.Fingerprint()
	return strings.Join([]string{
		InvitePrefix,
		base64.RawURLEncoding.EncodeToString(s.raw[:]),
		fp,
	}, ".")
}

// ParseInviteCode decodes an invite code produced by InviteCode.
func ParseInviteCode(code string) (*Secret, error) {
	parts := strings.Split(strings.TrimSpace(code), ".")
	if len(parts) != 3 || parts[0] != InvitePrefix {
		return nil, ErrInvalidInvite
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: bad base64", ErrInvalidInvite)
	}
	s, err := FromBytes(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidInvite, err)
	}
	if s.Fingerprint() != parts[2] {
		return nil, fmt.Errorf("%w: fingerprint mismatch", ErrInvalidInvite)
	}
	return s, nil
}

// Proof is a handshake proof value.
//
// It is HMAC(secret, "lanmsg-proof-v1" || nonce) which proves possession of
// the secret without sending it.
func (s *Secret) Proof(nonce []byte) []byte {
	mac := hmac.New(sha256.New, s.raw[:])
	mac.Write([]byte("lanmsg-proof-v1"))
	mac.Write(nonce)
	return mac.Sum(nil)
}

// VerifyProof checks a proof produced by Proof.
func (s *Secret) VerifyProof(nonce, proof []byte) error {
	if !hmac.Equal(s.Proof(nonce), proof) {
		return ErrBadProof
	}
	return nil
}

// Nonce generates a fresh random handshake nonce.
func Nonce() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("secret: read random: %w", err)
	}
	return b, nil
}

// DeriveKey derives a purpose-specific key from the secret.
//
// The purpose label is mixed in so that keys used for different purposes can
// never collide even though they come from the same secret.
func (s *Secret) DeriveKey(purpose string) ([]byte, error) {
	return s.DeriveKeyWithSalt(purpose, nil)
}

// DeriveKeyWithSalt derives a purpose-specific key, mixing in extra salt.
//
// The salt lets a caller bind a key to a specific context, such as one
// handshake, so that the same secret never produces the same key twice.
func (s *Secret) DeriveKeyWithSalt(purpose string, salt []byte) ([]byte, error) {
	// HKDF-SHA256 (RFC 5869): the fixed label is the salt, the purpose and
	// any caller salt are the info.
	if salt == nil {
		salt = []byte{}
	}
	info := append([]byte(purpose+"\x00"), salt...)
	return hkdf.Key(sha256.New, s.raw[:], []byte("lanmsg-hkdf-v1"), string(info), chacha20poly1305.KeySize)
}

// NewAEAD creates a cipher for the given purpose and nonce.
func (s *Secret) NewAEAD(purpose string, nonce []byte) (cipher.AEAD, error) {
	key, err := s.DeriveKey(purpose)
	if err != nil {
		return nil, err
	}
	return chacha20poly1305.New(key)
}
