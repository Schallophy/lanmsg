// Package transport carries protocol frames over an encrypted TCP session.
//
// A session begins with a handshake that proves both peers hold the same
// shared secret. After that, every frame is sealed with ChaCha20-Poly1305
// using a key derived from that secret, with separate keys per direction.
//
// On the wire each blob is:
//
//	length(4) | ciphertext
//
// where ciphertext is the AEAD output of the framed protocol message.
package transport

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"lanmsg/internal/protocol"
	"lanmsg/internal/secret"
)

// Errors returned by this package.
var (
	ErrHandshakeFailed = errors.New("transport: handshake failed")
	ErrClosed          = errors.New("transport: session closed")
	// ErrPending means the peer is waiting for the user to approve the
	// connection. The connection is still open.
	ErrPending = errors.New("transport: 等待对方确认")
	// ErrPaired means the peer had no secret and was handed an invite code
	// instead of a session.
	ErrPaired = errors.New("transport: 已配对")
	// ErrProbed says the peer only asked who is here and hung up. There is
	// no session: a probe carries no records.
	ErrProbed = errors.New("transport: 只是探测")
	// ErrKeyMismatch means the peer holds a different shared secret.
	ErrKeyMismatch = errors.New("transport: 密钥不匹配")
)

// Directional key labels. The two directions use distinct keys so that a
// frame can never be reflected back at its sender.
const (
	keyPurposeClientToServer = "lanmsg-c2s-v1"
	keyPurposeServerToClient = "lanmsg-s2c-v1"
)

// connCipher seals and opens blobs on one direction of a connection.
type connCipher struct {
	aead cipher.AEAD
	seq  uint64
}

// seal encrypts plaintext and returns the ciphertext blob.
//
// The nonce is prepended to the blob so that the receiver can open it
// without any additional state.
func (c *connCipher) seal(plaintext []byte) ([]byte, error) {
	nonce := c.nextNonce()
	body := c.aead.Seal(nil, nonce[:], plaintext, nil)
	out := make([]byte, 0, len(nonce)+len(body))
	out = append(out, nonce[:]...)
	out = append(out, body...)
	return out, nil
}

// open decrypts a ciphertext blob produced by seal.
func (c *connCipher) open(blob []byte) ([]byte, error) {
	if len(blob) < chacha20poly1305.NonceSize+chacha20poly1305.Overhead {
		return nil, fmt.Errorf("transport: short ciphertext")
	}
	var nonce [chacha20poly1305.NonceSize]byte
	copy(nonce[:], blob[:chacha20poly1305.NonceSize])
	body := blob[chacha20poly1305.NonceSize:]
	plain, err := c.aead.Open(nil, nonce[:], body, nil)
	if err != nil {
		return nil, fmt.Errorf("transport: decrypt: %w", err)
	}
	return plain, nil
}

// nextNonce returns the next counter value, encoded into the tail of the
// 24-byte nonce. The leading bytes are left zero: the key is unique per
// session, so only the counter needs to vary.
func (c *connCipher) nextNonce() [chacha20poly1305.NonceSize]byte {
	var nonce [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(nonce[chacha20poly1305.NonceSize-8:], c.seq)
	c.seq++
	return nonce
}

// Session is an encrypted, framed connection to a peer.
type Session struct {
	conn net.Conn

	// salt binds this session's keys to this specific handshake.
	salt []byte

	writeMu sync.Mutex
	writeC  *connCipher

	readMu sync.Mutex
	readC  *connCipher

	closeOnce sync.Once
	closed    chan struct{}
}

// HandshakeInfo describes a peer.
type HandshakeInfo struct {
	NodeID      string `json:"nodeId"`
	Name        string `json:"name"`
	Platform    string `json:"platform"`
	Fingerprint string `json:"fingerprint"`
	// HasSecret says the peer already holds a shared secret. A peer without
	// one is asking to pair.
	HasSecret bool `json:"hasSecret,omitempty"`
	// Invite is the invite code the peer handed out while pairing. It is
	// set only on the connecting side of a pairing connection.
	Invite string `json:"invite,omitempty"`
	// Records is how many records the peer holds, used to decide which side
	// keeps its key when two different logs meet.
	Records int `json:"records,omitempty"`
}

// PairingOffer is what a node is willing to give a peer that has no secret.
type PairingOffer struct {
	// Invite is the invite code to hand out.
	Invite string
	// Records is how many records this node holds, so the far side can tell
	// which log is the older one.
	Records int
	// Allow decides whether this particular peer may pair. It returns the
	// verdict and, when the decision waits for the user, a channel that
	// will carry the final answer.
	Allow func(info HandshakeInfo) (allow bool, wait <-chan bool, reason string)
}

// serverPair answers a client that could not prove it holds the secret.
//
// It runs only when pairing is offered. The verdict comes from the same
// approval path as a normal connection, so the user still gets to say no.
// The invite code is sent in the clear: the connection is not encrypted,
// because there is no shared secret to derive a key from. That is the price
// of pairing a node that has nothing yet.
func serverPair(conn net.Conn, me HandshakeInfo, hello protocol.Hello, offer *PairingOffer) (HandshakeInfo, []byte, []byte, bool, error) {
	peer := HandshakeInfo{
		NodeID:      hello.NodeID,
		Name:        hello.Name,
		Platform:    hello.Platform,
		Fingerprint: hello.Fingerprint,
	}
	allowed, wait, reason := offer.Allow(peer)
	if wait != nil {
		ack := protocol.HelloAck{Pending: true}
		payload, _ := protocol.MarshalJSON(ack)
		if err := protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHelloAck, Payload: payload}); err != nil {
			return peer, nil, nil, false, err
		}
		select {
		case allowed = <-wait:
		case <-time.After(3 * time.Minute):
			allowed = false
			reason = "请求超时"
		}
	}
	if !allowed {
		if reason == "" {
			reason = "对方拒绝了配对"
		}
		ack := protocol.HelloAck{Accepted: false, Reason: reason}
		payload, _ := protocol.MarshalJSON(ack)
		protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHelloAck, Payload: payload})
		return peer, nil, nil, false, fmt.Errorf("%w: %s", ErrHandshakeFailed, reason)
	}
	ack := protocol.HelloAck{
		Accepted:  true,
		Version:   protocol.Version,
		NodeID:    me.NodeID,
		Name:      me.Name,
		Platform:  me.Platform,
		HasSecret: true,
		Invite:    offer.Invite,
		Records:   offer.Records,
	}
	payload, err := protocol.MarshalJSON(ack)
	if err != nil {
		return peer, nil, nil, false, err
	}
	if err := protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHelloAck, Payload: payload}); err != nil {
		return peer, nil, nil, false, err
	}
	// No session: there is no shared secret to derive keys from. The client
	// adopts the invite and reconnects with it.
	return peer, nil, nil, true, nil
}

// Probe asks a node to identify itself without connecting.
//
// It is how a node finds out whether a machine runs lanmsg: the answer is
// the node's name, id and record count. The far side is not asked for
// approval, because nothing is being joined.
//
// The connection is closed afterwards. The caller decides what to do with
// the node it found.
func Probe(ctx context.Context, addr string, sec *secret.Secret, me HandshakeInfo) (HandshakeInfo, error) {
	d := net.Dialer{Timeout: 8 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return HandshakeInfo{}, fmt.Errorf("transport: dial %s: %w", addr, err)
	}
	defer conn.Close()

	nonce, err := secret.Nonce()
	if err != nil {
		return HandshakeInfo{}, err
	}
	hello := protocol.Hello{
		Version:     protocol.Version,
		NodeID:      me.NodeID,
		Name:        me.Name,
		Platform:    me.Platform,
		Fingerprint: sec.Fingerprint(),
		Nonce:       nonce,
		Proof:       sec.Proof(nonce),
		HasSecret:   true,
		Records:     me.Records,
		Probe:       true,
	}
	payload, err := protocol.MarshalJSON(hello)
	if err != nil {
		return HandshakeInfo{}, err
	}
	if err := protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHello, Payload: payload}); err != nil {
		return HandshakeInfo{}, err
	}

	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return HandshakeInfo{}, err
	}
	frame, err := protocol.ReadFrame(conn)
	if err != nil {
		return HandshakeInfo{}, fmt.Errorf("%w: read ack: %s", ErrHandshakeFailed, err)
	}
	if frame.Type != protocol.TypeHelloAck {
		return HandshakeInfo{}, fmt.Errorf("%w: unexpected frame %s", ErrHandshakeFailed, frame.Type)
	}
	var ack protocol.HelloAck
	if err := protocol.UnmarshalJSON(frame.Payload, &ack); err != nil {
		return HandshakeInfo{}, fmt.Errorf("%w: %s", ErrHandshakeFailed, err)
	}
	if !ack.Accepted {
		return HandshakeInfo{}, fmt.Errorf("%w: %s", ErrHandshakeFailed, ack.Reason)
	}
	return HandshakeInfo{
		NodeID:      ack.NodeID,
		Name:        ack.Name,
		Platform:    ack.Platform,
		Fingerprint: ack.Fingerprint,
		Records:     ack.Records,
	}, nil
}

// clientHandshake performs the connecting side of the handshake.
//
// It returns the handshake nonces so that the session keys can be bound to
// this specific connection.
func clientHandshake(ctx context.Context, conn net.Conn, sec *secret.Secret, me HandshakeInfo, onPending func()) (HandshakeInfo, []byte, []byte, error) {
	nonce, err := secret.Nonce()
	if err != nil {
		return HandshakeInfo{}, nil, nil, err
	}
	hello := protocol.Hello{
		Version:     protocol.Version,
		NodeID:      me.NodeID,
		Name:        me.Name,
		Platform:    me.Platform,
		Fingerprint: sec.Fingerprint(),
		Nonce:       nonce,
		Proof:       sec.Proof(nonce),
		HasSecret:   true,
		Records:     me.Records,
	}
	payload, err := protocol.MarshalJSON(hello)
	if err != nil {
		return HandshakeInfo{}, nil, nil, err
	}
	if err := protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHello, Payload: payload}); err != nil {
		return HandshakeInfo{}, nil, nil, err
	}

	if err := conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return HandshakeInfo{}, nil, nil, err
	}
	frame, err := protocol.ReadFrame(conn)
	if err != nil {
		return HandshakeInfo{}, nil, nil, fmt.Errorf("%w: read ack: %s", ErrHandshakeFailed, err)
	}
	conn.SetReadDeadline(time.Time{})
	if frame.Type != protocol.TypeHelloAck {
		return HandshakeInfo{}, nil, nil, fmt.Errorf("%w: unexpected frame %s", ErrHandshakeFailed, frame.Type)
	}
	ack, err := readHelloAck(ctx, conn, frame, onPending)
	if err != nil {
		return HandshakeInfo{}, nil, nil, err
	}
	if !ack.Accepted {
		reason := ack.Reason
		if reason == "" {
			reason = "对方拒绝了连接"
		}
		// A refusal that names the secret is a key mismatch, which the GUI
		// shows differently from a plain refusal.
		if reason == ErrKeyMismatch.Error()[len("transport: "):] {
			return HandshakeInfo{}, nil, nil, fmt.Errorf("%w: %w", ErrHandshakeFailed, ErrKeyMismatch)
		}
		return HandshakeInfo{}, nil, nil, fmt.Errorf("%w: %s", ErrHandshakeFailed, reason)
	}
	if ack.Version != protocol.Version {
		return HandshakeInfo{}, nil, nil, fmt.Errorf("%w: 对方协议版本 %d", ErrHandshakeFailed, ack.Version)
	}
	// The peer must prove it holds the same secret. A peer that answered
	// with an invite instead is telling us it is in a different log and is
	// willing to let us join it: that is a key mismatch, not a bad handshake,
	// and the caller turns it into a pairing request.
	if err := sec.VerifyProof(ack.Nonce, ack.Proof); err != nil {
		if ack.Invite != "" {
			return HandshakeInfo{
				NodeID:      ack.NodeID,
				Name:        ack.Name,
				Platform:    ack.Platform,
				Fingerprint: ack.Fingerprint,
				Records:     ack.Records,
			}, nil, nil, fmt.Errorf("%w: %w", ErrHandshakeFailed, ErrKeyMismatch)
		}
		return HandshakeInfo{}, nil, nil, fmt.Errorf("%w: %s", ErrHandshakeFailed, err)
	}
	return HandshakeInfo{
		NodeID:      ack.NodeID,
		Name:        ack.Name,
		Platform:    ack.Platform,
		Fingerprint: ack.Fingerprint,
		Records:     ack.Records,
	}, nonce, ack.Nonce, nil
}

// readHelloAck reads the handshake ack, following a pending ack to its
// final verdict.
//
// The server may send an ack with Pending set while it waits for the user to
// approve the connection. The client keeps waiting until the final ack
// arrives.
func readHelloAck(ctx context.Context, conn net.Conn, frame protocol.Frame, onPending func()) (protocol.HelloAck, error) {
	var ack protocol.HelloAck
	if err := protocol.UnmarshalJSON(frame.Payload, &ack); err != nil {
		return ack, fmt.Errorf("%w: %s", ErrHandshakeFailed, err)
	}
	pending := ack.Pending
	if pending && onPending != nil {
		onPending()
	}
	for ack.Pending {
		if err := conn.SetReadDeadline(time.Now().Add(3 * time.Minute)); err != nil {
			return ack, err
		}
		// The wait for the far side's user has to end when the caller
		// gives up. Otherwise a caller with a short budget — a probe, say —
		// sits here for the full three minutes, holding a connection the
		// far side is still asking about.
		if ctx != nil {
			stop := context.AfterFunc(ctx, func() {
				conn.SetDeadline(time.Now())
			})
			defer stop()
		}
		next, err := protocol.ReadFrame(conn)
		if err != nil {
			conn.SetReadDeadline(time.Time{})
			if ctx != nil && ctx.Err() != nil {
				return ack, ctx.Err()
			}
			return ack, fmt.Errorf("%w: read final ack: %s", ErrHandshakeFailed, err)
		}
		if next.Type != protocol.TypeHelloAck {
			conn.SetReadDeadline(time.Time{})
			return ack, fmt.Errorf("%w: unexpected frame %s", ErrHandshakeFailed, next.Type)
		}
		// Decode into a fresh value: the JSON decoder leaves fields that are
		// absent from the payload untouched, so reusing ack would keep the
		// Pending flag from the previous ack.
		var nextAck protocol.HelloAck
		if err := protocol.UnmarshalJSON(next.Payload, &nextAck); err != nil {
			conn.SetReadDeadline(time.Time{})
			return ack, fmt.Errorf("%w: %s", ErrHandshakeFailed, err)
		}
		ack = nextAck
	}
	conn.SetReadDeadline(time.Time{})
	if pending && !ack.Accepted {
		// The peer waited for its user and was refused.
		return ack, fmt.Errorf("%w: %s", ErrHandshakeFailed, ack.Reason)
	}
	return ack, nil
}

// ApprovalFunc decides whether an inbound connection may proceed.
//
// It returns the verdict and, when the decision waits for the user, a
// channel that will carry the final answer.
type ApprovalFunc func(info HandshakeInfo) (allow bool, wait <-chan bool, reason string)

func approveNow(allow bool, reason string) ApprovalFunc {
	return func(HandshakeInfo) (bool, <-chan bool, string) {
		return allow, nil, reason
	}
}

// serverHandshake performs the accepting side of the handshake.
//
// The approve callback decides what happens. When it returns a channel to
// wait on, the server tells the client it is waiting for the user, then
// sends the final verdict once the user has answered.
//
// When the client has no secret and pairing is allowed, the server accepts
// the connection and hands out its invite code. The connection is not
// encrypted in that case: there is no shared secret to derive keys from.
//
// The two bool results say what happened: paired means the peer took the
// invite and will reconnect, probed means the peer only asked who is here.
func serverHandshake(conn net.Conn, sec *secret.Secret, me HandshakeInfo, approve ApprovalFunc, pairing *PairingOffer) (HandshakeInfo, []byte, []byte, bool, bool, error) {
	conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	frame, err := protocol.ReadFrame(conn)
	if err != nil {
		return HandshakeInfo{}, nil, nil, false, false, fmt.Errorf("%w: read hello: %s", ErrHandshakeFailed, err)
	}
	conn.SetReadDeadline(time.Time{})
	if frame.Type != protocol.TypeHello {
		return HandshakeInfo{}, nil, nil, false, false, fmt.Errorf("%w: unexpected frame %s", ErrHandshakeFailed, frame.Type)
	}
	var hello protocol.Hello
	if err := protocol.UnmarshalJSON(frame.Payload, &hello); err != nil {
		return HandshakeInfo{}, nil, nil, false, false, fmt.Errorf("%w: %s", ErrHandshakeFailed, err)
	}
	if hello.Version != protocol.Version {
		return HandshakeInfo{}, nil, nil, false, false, fmt.Errorf("%w: 对方协议版本 %d", ErrHandshakeFailed, hello.Version)
	}
	// A probe only wants to know who is there, so it is answered before the
	// secret is checked. Asking the user about a probe would mean a prompt
	// for every machine on the network, and a node in another log could not
	// be recognised at all.
	if hello.Probe {
		probePeer := HandshakeInfo{
			NodeID:      hello.NodeID,
			Name:        hello.Name,
			Platform:    hello.Platform,
			Fingerprint: hello.Fingerprint,
		}
		nonce, err := secret.Nonce()
		if err != nil {
			return probePeer, nil, nil, false, false, err
		}
		ack := protocol.HelloAck{
			Accepted:    true,
			Probe:       true,
			Version:     protocol.Version,
			NodeID:      me.NodeID,
			Name:        me.Name,
			Platform:    me.Platform,
			Fingerprint: sec.Fingerprint(),
			Nonce:       nonce,
			Proof:       sec.Proof(nonce),
			Records:     me.Records,
		}
		payload, err := protocol.MarshalJSON(ack)
		if err != nil {
			return probePeer, nil, nil, false, false, err
		}
		if err := protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHelloAck, Payload: payload}); err != nil {
			return probePeer, nil, nil, false, false, err
		}
		return probePeer, hello.Nonce, nonce, false, true, nil
	}

	if err := sec.VerifyProof(hello.Nonce, hello.Proof); err != nil {
		// The client holds a different key, which now means "let me join
		// this log". It is not a refusal: the user is asked, exactly as for
		// a node with the right key that has never connected before. The
		// decision moves from "do you know the key" to "do I want this node
		// in my log", which is the question a person can actually answer.
		//
		// The invite is only sent after that answer, so a node that is not
		// allowed in never learns the key.
		if pairing != nil {
			peer, cnonce, snonce, paired, err := serverPair(conn, me, hello, pairing)
			return peer, cnonce, snonce, paired, false, err
		}
		ack := protocol.HelloAck{Accepted: false, Reason: "密钥不匹配"}
		payload, _ := protocol.MarshalJSON(ack)
		protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHelloAck, Payload: payload})
		return HandshakeInfo{}, nil, nil, false, false, fmt.Errorf("%w: %w", ErrHandshakeFailed, ErrKeyMismatch)
	}

	peer := HandshakeInfo{
		NodeID:      hello.NodeID,
		Name:        hello.Name,
		Platform:    hello.Platform,
		Fingerprint: hello.Fingerprint,
	}

	allowed, wait, reason := approve(peer)
	if wait != nil {
		// Tell the client to keep waiting for the user's answer.
		ack := protocol.HelloAck{Pending: true}
		payload, _ := protocol.MarshalJSON(ack)
		if err := protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHelloAck, Payload: payload}); err != nil {
			return peer, nil, nil, false, false, err
		}
		select {
		case allowed = <-wait:
		case <-time.After(3 * time.Minute):
			allowed = false
			reason = "请求超时"
		}
	}
	if !allowed {
		if reason == "" {
			reason = "对方拒绝了连接"
		}
		ack := protocol.HelloAck{Accepted: false, Reason: reason}
		payload, _ := protocol.MarshalJSON(ack)
		protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHelloAck, Payload: payload})
		return peer, nil, nil, false, false, fmt.Errorf("%w: %s", ErrHandshakeFailed, reason)
	}

	nonce, err := secret.Nonce()
	if err != nil {
		return peer, nil, nil, false, false, err
	}
	ack := protocol.HelloAck{
		Accepted:    true,
		Version:     protocol.Version,
		NodeID:      me.NodeID,
		Name:        me.Name,
		Platform:    me.Platform,
		Fingerprint: sec.Fingerprint(),
		Nonce:       nonce,
		Proof:       sec.Proof(nonce),
		Records:     me.Records,
	}
	payload, err := protocol.MarshalJSON(ack)
	if err != nil {
		return peer, nil, nil, false, false, err
	}
	if err := protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHelloAck, Payload: payload}); err != nil {
		return peer, nil, nil, false, false, err
	}
	return peer, hello.Nonce, nonce, false, false, nil
}

// Dial opens an encrypted session to a peer.
//
// onPending is called if the peer says it is waiting for its user to approve
// the connection. The dial then blocks until the user answers.
func Dial(ctx context.Context, addr string, sec *secret.Secret, me HandshakeInfo, onPending func()) (*Session, HandshakeInfo, error) {
	d := net.Dialer{Timeout: 8 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, HandshakeInfo{}, fmt.Errorf("transport: dial %s: %w", addr, err)
	}
	peer, clientNonce, serverNonce, err := clientHandshake(ctx, conn, sec, me, onPending)
	if err != nil {
		conn.Close()
		// Keep the peer: a key mismatch still tells the caller which node
		// answered and which log it is in, and that is what lets a node
		// found on the tailnet be registered as "there, but in another log".
		return nil, peer, err
	}
	s, err := newSession(conn, sec, true, clientNonce, serverNonce)
	if err != nil {
		conn.Close()
		return nil, HandshakeInfo{}, err
	}
	return s, peer, nil
}

// Accept completes the server side of the handshake and returns a session.
//
// pairing may be nil, in which case a peer that does not hold the secret is
// turned away. When it is set, such a peer is offered the invite code
// instead; Accept then returns a nil session and ErrPaired, and the caller
// should not use the connection.
func Accept(conn net.Conn, sec *secret.Secret, me HandshakeInfo, approve ApprovalFunc, pairing *PairingOffer) (*Session, HandshakeInfo, error) {
	peer, clientNonce, serverNonce, paired, probed, err := serverHandshake(conn, sec, me, approve, pairing)
	if err != nil {
		return nil, peer, err
	}
	if paired {
		return nil, peer, ErrPaired
	}
	if probed {
		// The peer only wanted to know who is here. It has the answer and
		// will hang up; there is no session to build.
		return nil, peer, ErrProbed
	}
	s, err := newSession(conn, sec, false, clientNonce, serverNonce)
	if err != nil {
		return nil, peer, err
	}
	return s, peer, nil
}

// DialPairing connects to a peer without a secret and asks to pair.
//
// It returns the invite code the peer handed out. The connection is closed
// afterwards: there is nothing to encrypt it with until the invite has been
// adopted.
func DialPairing(ctx context.Context, addr string, me HandshakeInfo, onPending func()) (string, HandshakeInfo, error) {
	d := net.Dialer{Timeout: 8 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", HandshakeInfo{}, fmt.Errorf("transport: dial %s: %w", addr, err)
	}
	defer conn.Close()

	// The hello carries no proof, because there is no secret to prove. The
	// server recognises the pairing request by that absence.
	hello := protocol.Hello{
		Version:   protocol.Version,
		NodeID:    me.NodeID,
		Name:      me.Name,
		Platform:  me.Platform,
		HasSecret: false,
	}
	payload, err := protocol.MarshalJSON(hello)
	if err != nil {
		return "", HandshakeInfo{}, err
	}
	if err := protocol.WriteFrame(conn, protocol.Frame{Type: protocol.TypeHello, Payload: payload}); err != nil {
		return "", HandshakeInfo{}, err
	}

	if err := conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return "", HandshakeInfo{}, err
	}
	frame, err := protocol.ReadFrame(conn)
	if err != nil {
		return "", HandshakeInfo{}, fmt.Errorf("%w: read ack: %s", ErrHandshakeFailed, err)
	}
	conn.SetReadDeadline(time.Time{})
	if frame.Type != protocol.TypeHelloAck {
		return "", HandshakeInfo{}, fmt.Errorf("%w: unexpected frame %s", ErrHandshakeFailed, frame.Type)
	}
	ack, err := readHelloAck(ctx, conn, frame, onPending)
	if err != nil {
		return "", HandshakeInfo{}, err
	}
	if !ack.Accepted {
		reason := ack.Reason
		if reason == "" {
			reason = "对方拒绝了配对"
		}
		return "", HandshakeInfo{}, fmt.Errorf("%w: %s", ErrHandshakeFailed, reason)
	}
	if ack.Invite == "" {
		return "", HandshakeInfo{}, fmt.Errorf("%w: 对方没有给出邀请码", ErrHandshakeFailed)
	}
	return ack.Invite, HandshakeInfo{
		NodeID:    ack.NodeID,
		Name:      ack.Name,
		Platform:  ack.Platform,
		HasSecret: true,
		Invite:    ack.Invite,
		Records:   ack.Records,
	}, nil
}

// newSession builds the cipher pair for an established connection.
//
// The session keys are derived from the shared secret *and* both handshake
// nonces. Binding the nonces in means every connection uses a fresh key, so
// the per-frame counter can never repeat a nonce across sessions.
func newSession(conn net.Conn, sec *secret.Secret, isClient bool, clientNonce, serverNonce []byte) (*Session, error) {
	salt := make([]byte, 0, len(clientNonce)+len(serverNonce))
	salt = append(salt, clientNonce...)
	salt = append(salt, serverNonce...)

	c2sKey, err := sec.DeriveKeyWithSalt(keyPurposeClientToServer, salt)
	if err != nil {
		return nil, err
	}
	s2cKey, err := sec.DeriveKeyWithSalt(keyPurposeServerToClient, salt)
	if err != nil {
		return nil, err
	}
	c2s, err := chacha20poly1305.New(c2sKey)
	if err != nil {
		return nil, err
	}
	s2c, err := chacha20poly1305.New(s2cKey)
	if err != nil {
		return nil, err
	}
	s := &Session{conn: conn, closed: make(chan struct{}), salt: salt}
	if isClient {
		s.writeC = &connCipher{aead: c2s}
		s.readC = &connCipher{aead: s2c}
	} else {
		s.writeC = &connCipher{aead: s2c}
		s.readC = &connCipher{aead: c2s}
	}
	return s, nil
}

// Write encrypts and sends a frame.
func (s *Session) Write(frame protocol.Frame) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	sealed, err := s.writeC.seal(frame.Encode())
	if err != nil {
		return err
	}
	out := make([]byte, 4+len(sealed))
	binary.BigEndian.PutUint32(out[:4], uint32(len(sealed)))
	copy(out[4:], sealed)
	if _, err := s.conn.Write(out); err != nil {
		return err
	}
	return nil
}

// Read receives and decrypts the next frame.
func (s *Session) Read() (protocol.Frame, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()

	plain, err := s.readBlob()
	if err != nil {
		return protocol.Frame{}, err
	}
	return decodePlainFrame(plain)
}

// readBlob reads one length-prefixed ciphertext blob.
func (s *Session) readBlob() ([]byte, error) {
	var lenBuf [4]byte
	if _, err := readFull(s.conn, lenBuf[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 || n > protocol.MaxPayload+256 {
		return nil, fmt.Errorf("transport: bad blob length %d", n)
	}
	ciphertext := make([]byte, n)
	if _, err := readFull(s.conn, ciphertext); err != nil {
		return nil, err
	}
	return s.readC.open(ciphertext)
}

// readFull reads exactly len(buf) bytes.
func readFull(r net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// decodePlainFrame parses a decrypted protocol frame.
func decodePlainFrame(plain []byte) (protocol.Frame, error) {
	if len(plain) < protocol.HeaderSize {
		return protocol.Frame{}, fmt.Errorf("transport: truncated frame")
	}
	return protocol.Frame{
		Type:    protocol.Type(plain[3]),
		Flags:   plain[4],
		Payload: plain[protocol.HeaderSize:],
	}, nil
}

// Close ends the session.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.conn.Close()
	})
	return nil
}

// Done reports when the session has been closed.
func (s *Session) Done() <-chan struct{} { return s.closed }

// RemoteAddr returns the remote address of the underlying connection.
func (s *Session) RemoteAddr() net.Addr { return s.conn.RemoteAddr() }

// RandomID returns a short random identifier for messages and attachments.
func RandomID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}

// sessionSalt returns the handshake salt a session's keys were derived from.
func sessionSalt(s *Session) []byte { return s.salt }
