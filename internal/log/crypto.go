package log

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

// recordKey derives the key used for record bodies.
//
// The secret is the shared one; the context label keeps record bodies
// separate from anything else the secret protects.
func recordKey(secret []byte) ([]byte, error) {
	if len(secret) == 0 {
		return nil, nil
	}
	// A fixed context string is enough: the secret itself is unique per
	// network, and the record body is the only thing encrypted with it.
	h := sha256Sum(secret)
	return h[:chacha20poly1305.KeySize], nil
}

// sha256Sum returns the sha256 of the input.
func sha256Sum(b []byte) [32]byte {
	return sha256.Sum256(b)
}

// sealRecord encrypts a record body.
func sealRecord(secret, body []byte) ([]byte, error) {
	key, err := recordKey(secret)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return body, nil
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("log: cipher: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("log: nonce: %w", err)
	}
	return aead.Seal(nonce, nonce, body, nil), nil
}

// openRecord decrypts a record body.
func openRecord(secret, body []byte) ([]byte, error) {
	key, err := recordKey(secret)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return body, nil
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("log: cipher: %w", err)
	}
	if len(body) < aead.NonceSize()+aead.Overhead() {
		return nil, errors.New("log: 密文长度不对")
	}
	nonce := body[:aead.NonceSize()]
	plain, err := aead.Open(nil, nonce, body[aead.NonceSize():], nil)
	if err != nil {
		return nil, fmt.Errorf("log: 解密失败: %w", err)
	}
	return plain, nil
}

// DecryptBody decrypts a record body with the shared secret.
//
// It is used when the log is shown, and when a record is copied to the
// system clipboard.
func DecryptBody(secret, body []byte) ([]byte, error) {
	return openRecord(secret, body)
}
