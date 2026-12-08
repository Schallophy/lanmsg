package app

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"lanmsg/internal/protocol"
	"lanmsg/internal/record"
	"lanmsg/internal/store"
	"lanmsg/internal/sync"
	"lanmsg/internal/transport"
)

// connectLoop periodically tries to connect to peers that are not yet
// connected.
func (a *App) connectLoop() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			a.tryConnectPeers()
		}
	}
}

// tryConnectPeers attempts one connection to each known peer.
//
// A node without a secret cannot connect at all; it pairs with a node that
// has one, which is the only way it can join the log.
func (a *App) tryConnectPeers() {
	a.mu.RLock()
	myFP := ""
	if a.secret != nil {
		myFP = a.secret.Fingerprint()
	}
	type candidate struct {
		id      string
		addr    string
		fp      string
		records int
	}
	var candidates []candidate
	for id, st := range a.peers {
		if _, connected := a.sessions[id]; connected {
			continue
		}
		if st.address == "" {
			continue
		}
		candidates = append(candidates, candidate{
			id:      id,
			addr:    st.address,
			fp:      st.view.Fingerprint,
			records: st.view.Records,
		})
	}
	a.mu.RUnlock()

	mine := a.recordCount()
	for _, c := range candidates {
		if c.fp != "" && c.fp != myFP {
			// Different keys: this node is not in our log. The side with
			// less history asks to join; the side with more waits to be
			// asked. Both sides compute the same answer from the same two
			// numbers, so exactly one asks.
			if mine > c.records || (mine == c.records && a.nodeID() < c.id) {
				continue
			}
			go a.pairWith(c.id, c.addr)
			continue
		}
		go a.connectTo(c.id, c.addr)
	}
}

// connectTo opens an encrypted session to a peer.
//
// The dial runs in the background because the peer may wait for its user to
// approve the connection.
func (a *App) connectTo(peerID, addr string) {
	a.mu.RLock()
	sec := a.secret
	a.mu.RUnlock()
	if sec == nil {
		return
	}

	a.mu.Lock()
	if _, busy := a.sessions[peerID]; busy {
		a.mu.Unlock()
		return
	}
	if a.dialing[peerID] {
		a.mu.Unlock()
		return
	}
	a.dialing[peerID] = true
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		delete(a.dialing, peerID)
		a.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()

	sess, peer, err := transport.Dial(ctx, addr, sec, transport.HandshakeInfo{
		NodeID:   a.nodeID(),
		Name:     a.name,
		Platform: hostPlatform(),
		Records:  a.recordCount(),
	}, func() {
		a.setPeerStatus(peerID, StatusPending)
	})
	if err != nil {
		a.setPeerStatus(peerID, statusForError(err))
		return
	}
	a.onSessionEstablished(peerID, sess, peer)
}

// setPeerStatus updates a peer's status in the view.
func (a *App) setPeerStatus(peerID string, status PeerStatus) {
	a.mu.Lock()
	if st, ok := a.peers[peerID]; ok {
		st.view.Status = status
	}
	a.mu.Unlock()
	a.emit(Event{Type: EventPeer, PeerID: peerID})
}

// statusForError maps a transport error onto a peer status.
func statusForError(err error) PeerStatus {
	switch {
	case errors.Is(err, transport.ErrPending):
		return StatusPending
	case errors.Is(err, transport.ErrKeyMismatch):
		return StatusKeyMismatch
	case errors.Is(err, transport.ErrHandshakeFailed):
		return StatusDenied
	default:
		return StatusOffline
	}
}

// onSessionEstablished records a live session with a peer.
func (a *App) onSessionEstablished(peerID string, sess *transport.Session, peer transport.HandshakeInfo) {
	a.mu.Lock()
	// Both nodes may dial each other, so a second session to the same peer
	// is normal. Close the old one instead of leaking its socket.
	if old, ok := a.sessions[peerID]; ok && old != sess {
		old.Close()
	}
	a.sessions[peerID] = sess
	a.outbox[peerID] = &sender{sess: sess, st: a.store, ctx: a.ctx}
	if st, ok := a.peers[peerID]; ok {
		st.view.Status = StatusConnected
		st.view.Name = peer.Name
		st.view.Fingerprint = peer.Fingerprint
		st.view.LastSeen = time.Now().UnixMilli()
	} else {
		a.peers[peerID] = &peerState{
			view: PeerView{
				ID:       peerID,
				Name:     peer.Name,
				Status:   StatusConnected,
				LastSeen: time.Now().UnixMilli(),
			},
		}
	}
	a.mu.Unlock()

	a.store.UpsertNode(a.ctx, store.Node{
		ID:       peerID,
		Name:     peer.Name,
		LastSeen: time.Now().UnixMilli(),
	})
	a.emit(Event{Type: EventConnected, PeerID: peerID})
	go a.readLoop(sess, peerID)
	go a.greet(sess)
}

// greet starts the sync exchange.
//
// Each side sends its clock, works out what the other is missing, and asks
// for it. Both sides do this, so the exchange converges whichever one
// connected first.
func (a *App) greet(sess *transport.Session) {
	syncer := sync.New(a.store)
	hello, err := syncer.Hello(a.ctx)
	if err != nil {
		return
	}
	payload, err := sync.Encode(hello)
	if err != nil {
		return
	}
	sess.Write(protocol.Frame{Type: protocol.TypeSyncHello, Payload: payload})
}

// handleInbound deals with a connection arriving from another node.
func (a *App) handleInbound(conn net.Conn) {
	a.mu.RLock()
	sec := a.secret
	a.mu.RUnlock()
	if sec == nil {
		// This node has no secret, so it cannot accept anyone: it is the one
		// that has to ask for one.
		conn.Close()
		return
	}

	approve := func(info transport.HandshakeInfo) (bool, <-chan bool, string) {
		approved, err := a.store.NodeApproved(a.ctx, info.NodeID)
		if err == nil && approved {
			return true, nil, ""
		}
		view := PeerView{
			ID:          info.NodeID,
			Name:        info.Name,
			Platform:    info.Platform,
			Fingerprint: info.Fingerprint,
			Status:      StatusPending,
		}
		a.pendingMu.Lock()
		sink := a.approvalSink
		a.pendingMu.Unlock()
		if sink == nil {
			return false, nil, "尚未准备接收消息"
		}

		result := make(chan bool, 1)
		a.pendingMu.Lock()
		a.pending[info.NodeID] = result
		a.pendingMu.Unlock()

		switch sink(view) {
		case ApprovalAllow:
			a.pendingMu.Lock()
			delete(a.pending, info.NodeID)
			a.pendingMu.Unlock()
			a.store.SetNodeApproved(a.ctx, info.NodeID, true)
			return true, nil, ""
		case ApprovalDeny:
			a.pendingMu.Lock()
			delete(a.pending, info.NodeID)
			a.pendingMu.Unlock()
			return false, nil, "对方拒绝了连接"
		}

		// The handler asked the user. The channel is handed to the
		// transport, which is its only reader.
		return false, result, ""
	}

	// A peer without the secret may ask for it, but only if this node is
	// willing to hand it out. The invite code travels in the clear in that
	// case; there is nothing to encrypt it with yet.
	pairing := &transport.PairingOffer{
		Invite:  a.InviteCode(),
		Records: a.recordCount(),
		Allow:   approve,
	}

	sess, peer, err := transport.Accept(conn, sec, transport.HandshakeInfo{
		NodeID:    a.nodeID(),
		Name:      a.name,
		Platform:  hostPlatform(),
		HasSecret: true,
		Records:   a.recordCount(),
	}, approve, pairing)
	if errors.Is(err, transport.ErrPaired) {
		// The peer adopted the invite; it will reconnect with it.
		conn.Close()
		a.emit(Event{Type: EventPeer, PeerID: peer.NodeID})
		return
	}
	if err != nil {
		conn.Close()
		return
	}
	a.onSessionEstablished(peer.NodeID, sess, peer)
}

// readLoop processes incoming frames until the session ends.
func (a *App) readLoop(sess *transport.Session, peerID string) {
	defer sess.Close()

	syncer := sync.New(a.store)
	for {
		frame, err := sess.Read()
		if err != nil {
			a.mu.Lock()
			current := a.sessions[peerID] == sess
			if current {
				delete(a.sessions, peerID)
				delete(a.outbox, peerID)
				if st, ok := a.peers[peerID]; ok {
					st.view.Status = StatusOffline
				}
			}
			a.mu.Unlock()
			if current {
				a.emit(Event{Type: EventPeer, PeerID: peerID})
			}
			return
		}
		if err := a.handleFrame(sess, peerID, frame, syncer); err != nil {
			// A bad frame ends the session; the peer can reconnect.
			return
		}
	}
}

// handleFrame dispatches one incoming frame.
func (a *App) handleFrame(sess *transport.Session, peerID string, frame protocol.Frame, syncer *sync.Service) error {
	switch frame.Type {
	case protocol.TypeSyncHello, protocol.TypeSyncRequest, protocol.TypeRecord:
		msg, err := sync.Decode(frame.Payload)
		if err != nil {
			return err
		}
		return a.handleSync(sess, peerID, msg, syncer)
	case protocol.TypePing:
		return sess.Write(protocol.Frame{Type: protocol.TypePong})
	}
	return nil
}

// handleSync processes a sync message and answers it.
func (a *App) handleSync(sess *transport.Session, peerID string, msg sync.Message, syncer *sync.Service) error {
	// Records that arrive are stored, shown, and passed on.
	//
	// Relaying only what is new keeps a record from going round the network
	// forever: a node that already has it stays quiet.
	for _, rec := range msg.Records {
		added, err := a.log.Apply(a.ctx, rec, msg.Attachments, msg.AttachmentsFor(rec.ID))
		if err != nil {
			// A record that fails to verify is dropped, but the session
			// carries on.
			continue
		}
		if !added {
			continue
		}
		// A tombstone names records that are now gone. The window has to be
		// told about each one, because the record itself may already be
		// shown: dropping only the tombstone would leave the deleted message
		// on screen.
		if target, ok := rec.DeleteTarget(); ok && rec.Kind == record.KindDelete {
			a.emitDeletion(target)
		}
		a.emitRecord(rec)
		a.pushToPeersExcept(rec, peerID)
		a.bumpRecordCount()
	}

	reply, err := syncer.Handle(a.ctx, msg, sessionPeer{sess: sess})
	if err != nil {
		return err
	}
	if len(reply.Records) == 0 {
		return nil
	}
	payload, err := sync.Encode(reply)
	if err != nil {
		return err
	}
	return sess.Write(protocol.Frame{Type: protocol.TypeRecord, Payload: payload})
}

// sessionPeer sends sync messages over a session.
type sessionPeer struct {
	sess *transport.Session
}

// Send delivers a message to the peer.
func (p sessionPeer) Send(ctx context.Context, msg sync.Message) error {
	payload, err := sync.Encode(msg)
	if err != nil {
		return err
	}
	return p.sess.Write(protocol.Frame{Type: protocol.TypeSyncRequest, Payload: payload})
}

// emitRecord tells the GUI about a record that arrived.
//
// When the user asked for it, the record's content goes onto the system
// clipboard as well, so that a message written on the other machine can be
// pasted straight into the editor here.
func (a *App) emitRecord(rec record.Record) {
	// Read the record back before showing it. A tombstone can arrive before
	// the record it names, and the copy that just came off the wire still
	// says it is alive; the store knows better.
	if stored, err := a.store.RecordsFrom(a.ctx, rec.ID.Origin, rec.ID.Seq, rec.ID.Seq); err == nil && len(stored) == 1 {
		rec = stored[0]
	}
	view, err := a.viewOf(rec)
	if err != nil {
		return
	}
	a.emit(Event{Type: EventMessage, PeerID: rec.ID.Origin, Message: &view})
	a.autoCopy(view)
}

// emitDeletion tells the window that the records a tombstone names are gone.
func (a *App) emitDeletion(target record.Target) {
	a.emit(Event{
		Type:   EventDeleted,
		PeerID: target.Origin,
		Gone:   &GoneRange{Origin: target.Origin, From: target.From, To: target.To},
	})
}

// autoCopy puts a record's content on the clipboard when the setting is on.
//
// Only records from other nodes are copied: echoing back what this node just
// wrote would overwrite whatever the user had copied.
func (a *App) autoCopy(view MessageView) {
	if view.Origin == a.nodeID() || view.Deleted || view.Kind == string(record.KindDelete) {
		return
	}
	if !a.AutoCopyEnabled() {
		return
	}
	// The clipboard write can block while another process holds it, so it
	// runs off the receive loop.
	go func() {
		switch record.Kind(view.Kind) {
		case record.KindText:
			if strings.TrimSpace(view.Body) != "" && a.copyText != nil {
				a.copyText(a.ctx, view.Body)
			}
		case record.KindImage:
			for _, f := range view.Files {
				if strings.HasPrefix(f.MIME, "image/") && f.Path != "" && a.copyImage != nil {
					a.copyImage(a.ctx, f.Path)
					return
				}
			}
		}
	}()
}

// viewOf builds the GUI view of a record.
func (a *App) viewOf(rec record.Record) (MessageView, error) {
	view := MessageView{
		ID:      rec.ID.String(),
		Origin:  rec.ID.Origin,
		Kind:    string(rec.Kind),
		At:      rec.At,
		Deleted: rec.Deleted,
	}
	if rec.ReplyTo != nil {
		view.ReplyTo = rec.ReplyTo.String()
	}

	body := rec.Body
	if rec.Kind == record.KindDelete {
		// A tombstone's body is a packed range, not text. Show the range it
		// names, or nothing if it cannot be read.
		if target, ok := rec.DeleteTarget(); ok {
			body = []byte(target.String())
		} else {
			body = nil
		}
	} else if !rec.Deleted {
		// The log tries every key this node holds, so a record written
		// before a key change still reads.
		if a.log != nil {
			body = a.log.Decrypt(body)
		}
	}
	view.Body = string(body)

	atts, err := a.store.Attachments(a.ctx, rec.ID)
	if err == nil {
		for _, att := range atts {
			fv := FileView{
				ID:   att.Hash,
				Name: att.Name,
				MIME: att.MIME,
				Size: att.Size,
			}
			// The webview fetches the bytes through /attachment/<id>, so it
			// needs the path the handler should serve.
			if path, err := a.store.AttachmentPath(a.ctx, att.Hash); err == nil {
				fv.Path = path
			}
			if strings.HasPrefix(att.MIME, "image/") {
				fv.ImageURL = "/attachment/" + att.Hash
			}
			view.Files = append(view.Files, fv)
		}
	}
	return view, nil
}
