package app

import (
	"context"
	"fmt"
	"time"

	"lanmsg/internal/secret"
	"lanmsg/internal/transport"
)

// pairingTimeout bounds how long a pairing attempt may take.
//
// The far side may be waiting for its user to answer, so this is generous.
const pairingTimeout = 3 * time.Minute

// pairWith asks a peer for its invite code and adopts it.
//
// It is the path a node takes when it has no secret yet: it cannot connect,
// but it can ask. The far side decides whether to hand the secret over, and
// its user gets the same approval prompt as for any other connection.
//
// Once the invite is adopted the node reconnects with it and joins the log.
func (a *App) pairWith(peerID, addr string) error {
	a.mu.Lock()
	if a.pairing[peerID] {
		a.mu.Unlock()
		return nil
	}
	a.pairing[peerID] = true
	me := transport.HandshakeInfo{
		NodeID:   a.nodeID(),
		Name:     a.name,
		Platform: hostPlatform(),
	}
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		delete(a.pairing, peerID)
		a.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(a.ctx, pairingTimeout)
	defer cancel()

	a.setPeerStatus(peerID, StatusPending)
	code, peer, err := transport.DialPairing(ctx, addr, me, nil)
	if err != nil {
		a.setPeerStatus(peerID, statusForError(err))
		return err
	}

	// Decide which side is the log. The one with more history wins, because
	// adopting the other's key would leave everything it wrote readable only
	// by itself. Equal history (including both empty) is broken by node id so
	// that exactly one side yields; otherwise both would ask each other and
	// both would end up with the other's key.
	mine := a.recordCount()
	if mine > peer.Records || (mine == peer.Records && a.nodeID() < peer.NodeID) {
		a.setPeerStatus(peerID, StatusOffline)
		return nil
	}

	// Adopt the log's key. setSecret files the one this node had into its
	// history, so records written before joining still read.
	sec, err := secret.ParseInviteCode(code)
	if err != nil {
		a.setPeerStatus(peerID, StatusKeyMismatch)
		return fmt.Errorf("app: 对方给的密钥无法解析: %w", err)
	}
	if err := a.setSecret(sec); err != nil {
		a.setPeerStatus(peerID, StatusKeyMismatch)
		return fmt.Errorf("app: 加入日志: %w", err)
	}
	if err := a.rebuildLog(); err != nil {
		return err
	}

	// The key is now shared, so a normal connection can follow. Without
	// this the two nodes agree on a key but never exchange a record: the
	// pairing connection itself carries no log.
	a.setPeerStatus(peerID, StatusOffline)
	a.emit(Event{Type: EventNotice, PeerID: peerID, Text: "已加入"})
	go a.connectTo(peerID, addr)
	return nil
}

// PairWith asks a peer to hand over its invite code.
//
// The GUI calls this when the user picks a node that was discovered while
// this machine had no secret.
func (a *App) PairWith(peerID string) error {
	a.mu.RLock()
	st, ok := a.peers[peerID]
	addr := ""
	if ok {
		addr = st.address
	}
	a.mu.RUnlock()
	if addr == "" {
		return fmt.Errorf("app: 找不到 %s 的地址", peerID)
	}
	return a.pairWith(peerID, addr)
}
