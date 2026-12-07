package transport

import (
	"context"
	"net"
	"testing"

	"lanmsg/internal/secret"
)

// TestSessionsUseDistinctKeys guards against nonce reuse.
//
// If every session derived the same key from the secret alone, then the
// per-frame counters of two different sessions would produce the same
// ChaCha20 nonce under the same key, which breaks the cipher outright.
// Binding the handshake nonces into the derivation makes each session's key
// unique.
func TestSessionsUseDistinctKeys(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	newSessionPair := func() (client *Session, server *Session) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		serverReady := make(chan *Session, 1)
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			sess, _, err := Accept(conn, sec, HandshakeInfo{}, func(HandshakeInfo) (bool, <-chan bool, string) {
				return true, nil, ""
			}, nil)
			if err != nil {
				return
			}
			serverReady <- sess
		}()
		c, _, err := Dial(context.Background(), ln.Addr().String(), sec, HandshakeInfo{}, nil)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		s := <-serverReady
		ln.Close()
		return c, s
	}

	c1, s1 := newSessionPair()
	defer c1.Close()
	defer s1.Close()
	c2, s2 := newSessionPair()
	defer c2.Close()
	defer s2.Close()

	if c1.writeC.aead == c2.writeC.aead {
		t.Fatal("two sessions share the same AEAD instance")
	}
	// The raw key material must differ, not just the wrapper.
	k1, err := sec.DeriveKeyWithSalt(keyPurposeClientToServer, sessionSalt(c1))
	if err != nil {
		t.Fatal(err)
	}
	k2, err := sec.DeriveKeyWithSalt(keyPurposeClientToServer, sessionSalt(c2))
	if err != nil {
		t.Fatal(err)
	}
	if string(k1) == string(k2) {
		t.Fatal("two sessions derived the same key")
	}
}
