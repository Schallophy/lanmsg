package app

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	code, _, err := transport.DialPairing(ctx, addr, me, nil)
	if err != nil {
		a.setPeerStatus(peerID, statusForError(err))
		return err
	}

	if err := a.SetInviteCode(code); err != nil {
		a.setPeerStatus(peerID, StatusKeyMismatch)
		return fmt.Errorf("app: 采用对方的邀请码: %w", err)
	}

	// The invite is now stored; a normal connection can follow.
	a.setPeerStatus(peerID, StatusOffline)
	a.emit(Event{Type: EventNotice, PeerID: peerID, Text: "已配对"})
	return nil
}

// PairWith asks a peer to hand over its invite code.
//
// The GUI calls this when the user picks a node that was discovered while
// this machine had no secret.
func (a *App) PairWith(peerID string) error {
	if a.HasSecret() {
		return errors.New("app: 已经有密钥了，无需配对")
	}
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
