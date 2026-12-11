package app

import (
	"context"
	"strconv"
	"time"

	"lanmsg/internal/store"
	"lanmsg/internal/tailscale"
	"lanmsg/internal/transport"
)

// tailscaleProbeInterval is how often the tailnet is swept for new nodes.
//
// The tailnet changes slowly — a machine joins or leaves — so there is no
// reason to look more often than this.
const tailscaleProbeInterval = 30 * time.Second

// startTailscaleDiscovery begins probing the tailnet for lanmsg nodes.
//
// It runs alongside mDNS and broadcast rather than replacing them: a machine
// may be reachable both ways, and both report the same node under the same
// id.
func (a *App) startTailscaleDiscovery(ctx context.Context) {
	go func() {
		// Probe once at startup, then on a timer.
		a.probeTailnet(ctx)
		ticker := time.NewTicker(tailscaleProbeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.probeTailnet(ctx)
			}
		}
	}()
}

// probeTailnet dials every online tailnet peer that could be a lanmsg node.
//
// A peer is registered only after it answers a handshake, so a tailnet full
// of machines that do not run lanmsg costs a few timeouts and nothing else.
// The probe never asks the far side for approval: a node in another log
// answers with a key mismatch, which is enough to know it runs lanmsg.
func (a *App) probeTailnet(ctx context.Context) {
	lookup := a.tailscalePeers
	if lookup == nil {
		lookup = tailscale.Lookup
	}
	peers := lookup(ctx)
	if len(peers) == 0 {
		return
	}

	a.mu.RLock()
	sec := a.secret
	port := a.tailscalePort
	if port == 0 {
		port = a.port
	}
	a.mu.RUnlock()
	if sec == nil || port == 0 {
		return
	}

	for _, p := range peers {
		if ctx.Err() != nil {
			return
		}
		// A peer already connected on this address is left alone; the
		// session loop keeps it alive.
		if a.hasSessionOnAddress(p.IP, port) {
			continue
		}
		a.probeTailscalePeer(ctx, p, port)
	}
}

// probeTailscalePeer asks one address whether it runs lanmsg.
//
// It is deliberately quiet: no approval prompt, no status change on failure.
// The only outcome that matters is "a lanmsg node is there", and that is
// what gets registered.
func (a *App) probeTailscalePeer(ctx context.Context, p tailscale.Peer, port int) {
	a.mu.RLock()
	sec := a.secret
	a.mu.RUnlock()
	if sec == nil {
		return
	}

	addr := p.IP + ":" + strconv.Itoa(port)
	dialCtx, cancel := context.WithTimeout(ctx, tailscale.ProbeTimeout)
	defer cancel()

	// A probe, not a connection: it asks who is there and hangs up. The far
	// side is not asked to approve anything, because nothing is being
	// joined. The node it found is registered, and the ordinary rules
	// decide whether to pair with it or connect to it.
	peer, err := transport.Probe(dialCtx, addr, sec, transport.HandshakeInfo{
		NodeID:   a.nodeID(),
		Name:     a.name,
		Platform: hostPlatform(),
		Records:  a.recordCount(),
	})
	if err != nil {
		return
	}
	a.registerTailscalePeer(p, peer, port)
}

// registerTailscalePeer adds a node found on the tailnet to the peer list.
//
// The entry is the same shape mDNS produces, so everything downstream — the
// connect loop, the pairing rules, the window — treats it identically.
//
// port is the port the probe dialled. It is not necessarily this node's own
// port: the far side may listen elsewhere, and the address has to be the one
// the probe actually reached.
func (a *App) registerTailscalePeer(p tailscale.Peer, info transport.HandshakeInfo, port int) {
	if info.NodeID == "" || info.NodeID == a.nodeID() {
		return
	}

	addr := p.IP + ":" + strconv.Itoa(port)
	hasSecret := a.HasSecret()

	a.mu.Lock()
	state, ok := a.peers[info.NodeID]
	if !ok {
		state = &peerState{}
		a.peers[info.NodeID] = state
	}
	state.address = addr
	status := StatusOffline
	if !hasSecret && info.Fingerprint != "" {
		status = StatusPairable
	}
	state.view = PeerView{
		ID:          info.NodeID,
		Name:        info.Name,
		Platform:    info.Platform,
		Fingerprint: info.Fingerprint,
		Status:      status,
		Address:     addr,
		LastSeen:    time.Now().UnixMilli(),
		Records:     info.Records,
	}
	if _, connected := a.sessions[info.NodeID]; connected {
		state.view.Status = StatusConnected
	}
	a.mu.Unlock()

	a.store.UpsertNode(a.ctx, store.Node{
		ID:          info.NodeID,
		Name:        info.Name,
		Fingerprint: info.Fingerprint,
		LastSeen:    time.Now().UnixMilli(),
	})
	a.emit(Event{Type: EventPeer, PeerID: info.NodeID})
}

// hasSessionOnAddress reports whether a live session already points at addr.
func (a *App) hasSessionOnAddress(ip string, port int) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for id := range a.sessions {
		st, ok := a.peers[id]
		if !ok {
			continue
		}
		if st.address == ip+":"+strconv.Itoa(port) {
			return true
		}
	}
	return false
}
