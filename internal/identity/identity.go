// Package identity holds a node's cryptographic identity.
//
// A node has two keys:
//
//   - an Ed25519 key pair, which signs every record it writes. It proves who
//     wrote a record; it is not used for encryption.
//   - the shared secret, held by the secret package, which encrypts record
//     bodies and attachment bytes.
//
// The public key travels with the node. The fingerprint is what a user
// compares when pairing, so it is short and grouped.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// FingerprintGroups is how many groups the fingerprint is split into.
const FingerprintGroups = 8

// FingerprintBytes is how many bytes of the public key the fingerprint uses.
const FingerprintBytes = 8

// Errors returned by this package.
var (
	ErrBadFingerprint = errors.New("identity: malformed fingerprint")
	ErrBadSignature   = errors.New("identity: signature does not verify")
)

// Identity is a node's identity.
type Identity struct {
	// NodeID is a random identifier, unique to this installation.
	NodeID string
	// Public is the Ed25519 public key.
	Public ed25519.PublicKey

	private ed25519.PrivateKey
}

// New creates an identity with a fresh key pair and a fresh node id.
func New() (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("identity: generate key: %w", err)
	}
	id, err := randomNodeID()
	if err != nil {
		return nil, err
	}
	return &Identity{NodeID: id, Public: pub, private: priv}, nil
}

// NewFromKey rebuilds an identity from a stored private key and node id.
func NewFromKey(nodeID string, priv ed25519.PrivateKey) (*Identity, error) {
	if nodeID == "" {
		return nil, errors.New("identity: node id is required")
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("identity: private key has the wrong size")
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("identity: cannot derive the public key")
	}
	return &Identity{NodeID: nodeID, Public: pub, private: priv}, nil
}

// randomNodeID returns a random node identifier.
func randomNodeID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("identity: read random: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// Sign signs a message with the node's private key.
func (i *Identity) Sign(msg []byte) []byte {
	if i == nil || i.private == nil {
		return nil
	}
	return ed25519.Sign(i.private, msg)
}

// Private returns the private key.
//
// It is used to store the identity between runs. The key must be protected
// at rest; see the keychain.
func (i *Identity) Private() ed25519.PrivateKey {
	if i == nil {
		return nil
	}
	return i.private
}

// Verify checks a signature against a public key.
func Verify(pub ed25519.PublicKey, msg, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: bad public key size", ErrBadSignature)
	}
	if !ed25519.Verify(pub, msg, sig) {
		return ErrBadSignature
	}
	return nil
}

// Fingerprint renders a public key as a short grouped string.
//
// The format is "ab:cd:ef:..." with FingerprintGroups groups of two hex
// digits. It is what a user compares when pairing.
func Fingerprint(pub ed25519.PublicKey) string {
	if len(pub) < FingerprintBytes {
		return ""
	}
	parts := make([]string, 0, FingerprintGroups)
	for i := 0; i < FingerprintBytes; i += 2 {
		parts = append(parts, hex.EncodeToString(pub[i:i+2]))
	}
	return strings.Join(parts, ":")
}

// ParseFingerprint turns a grouped fingerprint back into a public key.
//
// It only recovers the first FingerprintBytes of the key; the rest is
// discarded. A fingerprint is for a human to compare, not for a key to be
// reconstructed.
func ParseFingerprint(s string) ([]byte, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) == 0 || len(parts) > FingerprintGroups {
		return nil, ErrBadFingerprint
	}
	out := make([]byte, 0, FingerprintBytes)
	for _, p := range parts {
		if len(p) == 0 || len(p) > 2 {
			return nil, fmt.Errorf("%w: bad group %q", ErrBadFingerprint, p)
		}
		b, err := hex.DecodeString(p)
		if err != nil {
			return nil, fmt.Errorf("%w: bad group %q", ErrBadFingerprint, p)
		}
		out = append(out, b...)
	}
	if len(out) < FingerprintBytes {
		return nil, fmt.Errorf("%w: too short", ErrBadFingerprint)
	}
	return out, nil
}
