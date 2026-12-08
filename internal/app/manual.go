package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"lanmsg/internal/secret"
	"lanmsg/internal/store"
	"lanmsg/internal/transport"
)

// ConnectTo dials a node at an address the user typed.
//
// It is the fallback for networks where mDNS does not work: a Tailscale
// extension that drops multicast, a guest Wi-Fi that blocks it, a router
// that does not forward it. The user types "host" or "host:port" and the
// connection is the same one mDNS would have made.
//
// The peer still has to approve, exactly as for a discovered node.
func (a *App) ConnectTo(address string) error {
	addr, err := normalizeAddress(address, a.Port())
	if err != nil {
		return err
	}
	// Dial without a known peer id. The handshake tells us who it is.
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()

	a.mu.RLock()
	sec := a.secret
	a.mu.RUnlock()
	if sec == nil {
		return ErrNoSecret
	}

	sess, peer, err := transport.Dial(ctx, addr, sec, transport.HandshakeInfo{
		NodeID:    a.nodeID(),
		Name:      a.name,
		Platform:  hostPlatform(),
		HasSecret: true,
	}, nil)
	if errors.Is(err, transport.ErrKeyMismatch) {
		// The far side is in a different log. Ask to join it; the user there
		// decides. This is the same thing the automatic path does when it
		// sees a peer with another key, so typing an address behaves the
		// way a discovered peer does.
		return a.ConnectToPair(addr)
	}
	if err != nil {
		return fmt.Errorf("app: 连接 %s: %w", addr, err)
	}

	a.rememberManual(peer, addr)
	a.onSessionEstablished(peer.NodeID, sess, peer)
	return nil
}

// ConnectToPair asks a node at an address for its invite code.
//
// It is the manual version of pairing, for a node that has no secret and
// cannot find anyone over mDNS.
func (a *App) ConnectToPair(address string) error {
	addr, err := normalizeAddress(address, a.Port())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, pairingTimeout)
	defer cancel()

	code, peer, err := transport.DialPairing(ctx, addr, transport.HandshakeInfo{
		NodeID:   a.nodeID(),
		Name:     a.name,
		Platform: hostPlatform(),
		Records:  a.recordCount(),
	}, nil)
	if err != nil {
		return fmt.Errorf("app: 配对 %s: %w", addr, err)
	}

	// The side with more history is the log; it does not adopt the other's
	// key, or it would lose the ability to read what it wrote.
	mine := a.recordCount()
	if mine > peer.Records || (mine == peer.Records && a.nodeID() < peer.NodeID) {
		a.rememberManual(peer, addr)
		return nil
	}

	sec, err := secret.ParseInviteCode(code)
	if err != nil {
		return err
	}
	if err := a.setSecret(sec); err != nil {
		return err
	}
	if err := a.rebuildLog(); err != nil {
		return err
	}
	a.rememberManual(peer, addr)
	// Now that both sides share a key, connect for real so the log syncs.
	a.connectTo(peer.NodeID, addr)
	return nil
}

// rememberManual records a peer reached by address, so that it appears in
// the list and is retried like a discovered one.
func (a *App) rememberManual(peer transport.HandshakeInfo, addr string) {
	a.mu.Lock()
	st, ok := a.peers[peer.NodeID]
	if !ok {
		st = &peerState{}
		a.peers[peer.NodeID] = st
	}
	st.address = addr
	if st.view.ID == "" {
		st.view.ID = peer.NodeID
	}
	if st.view.Name == "" {
		st.view.Name = peer.Name
	}
	st.view.Platform = peer.Platform
	st.view.Fingerprint = peer.Fingerprint
	st.view.Address = addr
	st.view.LastSeen = time.Now().UnixMilli()
	a.mu.Unlock()

	a.store.UpsertNode(a.ctx, store.Node{
		ID:          peer.NodeID,
		Name:        peer.Name,
		Fingerprint: peer.Fingerprint,
		LastSeen:    time.Now().UnixMilli(),
	})
	a.emit(Event{Type: EventPeer, PeerID: peer.NodeID})
}

// ForgetPeer drops a peer from the list, including the remembered address.
//
// It is how a user removes a manual connection that no longer works.
func (a *App) ForgetPeer(peerID string) error {
	a.mu.Lock()
	if sess, ok := a.sessions[peerID]; ok {
		sess.Close()
		delete(a.sessions, peerID)
	}
	delete(a.outbox, peerID)
	delete(a.peers, peerID)
	a.mu.Unlock()

	if err := a.store.ForgetNode(a.ctx, peerID); err != nil {
		return err
	}
	a.emit(Event{Type: EventPeer, PeerID: peerID})
	return nil
}

// normalizeAddress turns what a user typed into a dial address.
//
// "host" gets the default port; "host:port" is kept; a bare IPv6 address is
// bracketed. A port that is not a number is a mistake worth naming.
func normalizeAddress(input string, defaultPort int) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", errors.New("app: 请填写地址")
	}
	if defaultPort <= 0 {
		defaultPort = DefaultPort
	}

	// Already host:port? net.SplitHostPort tells us.
	if host, port, err := net.SplitHostPort(s); err == nil {
		if host == "" {
			return "", fmt.Errorf("app: 地址 %q 缺少主机", s)
		}
		if port == "" {
			// A trailing colon means "use the default port".
			return net.JoinHostPort(host, strconv.Itoa(defaultPort)), nil
		}
		if _, err := strconv.Atoi(port); err != nil {
			return "", fmt.Errorf("app: 端口 %q 不是数字", port)
		}
		return net.JoinHostPort(host, port), nil
	}

	// A bare IPv6 address has colons but no brackets.
	if strings.Count(s, ":") > 1 && !strings.Contains(s, "[") {
		return net.JoinHostPort(s, strconv.Itoa(defaultPort)), nil
	}

	// A bare host, possibly with a trailing colon.
	s = strings.TrimSuffix(s, ":")
	if strings.Contains(s, " ") {
		return "", fmt.Errorf("app: 地址 %q 无效", s)
	}
	return net.JoinHostPort(s, strconv.Itoa(defaultPort)), nil
}
