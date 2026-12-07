package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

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
	if !a.HasSecret() {
		return errors.New("app: 先设置共享密钥，再手动连接")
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
	if a.HasSecret() {
		return errors.New("app: 已经有密钥了，无需配对")
	}

	ctx, cancel := context.WithTimeout(a.ctx, pairingTimeout)
	defer cancel()

	code, peer, err := transport.DialPairing(ctx, addr, transport.HandshakeInfo{
		NodeID:   a.nodeID(),
		Name:     a.name,
		Platform: hostPlatform(),
	}, nil)
	if err != nil {
		return fmt.Errorf("app: 配对 %s: %w", addr, err)
	}
	if err := a.SetInviteCode(code); err != nil {
		return err
	}
	a.rememberManual(peer, addr)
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
