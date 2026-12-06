package app

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"lanmsg/internal/clip"
	"lanmsg/internal/protocol"
	"lanmsg/internal/store"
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
func (a *App) tryConnectPeers() {
	a.mu.RLock()
	if a.sec == nil {
		a.mu.RUnlock()
		return
	}
	type candidate struct {
		id   string
		addr string
	}
	var candidates []candidate
	for id, st := range a.peers {
		if _, connected := a.sessions[id]; connected {
			continue
		}
		if st.address == "" {
			continue
		}
		candidates = append(candidates, candidate{id: id, addr: st.address})
	}
	a.mu.RUnlock()

	for _, c := range candidates {
		// The dial may block while the peer asks its user for approval.
		go a.connectTo(c.id, c.addr)
	}
}

// connectTo opens an encrypted session to a peer.
//
// The dial runs in the background because the peer may wait for its user to
// approve the connection.
func (a *App) connectTo(peerID, addr string) {
	a.mu.RLock()
	sec := a.sec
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
		// An attempt is already in flight; it may be waiting for approval.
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
		NodeID:   a.nodeID,
		Name:     a.name,
		Platform: hostPlatform(),
	}, func() {
		// The peer is waiting for its user to approve.
		a.setPeerStatus(peerID, StatusPending)
	})
	if err != nil {
		a.setPeerStatus(peerID, statusForError(err))
		return
	}
	a.onSessionEstablished(peerID, sess, peer)
}

// statusForError maps a transport error onto a peer status.
func statusForError(err error) PeerStatus {
	switch {
	case errors.Is(err, transport.ErrPending):
		return StatusPending
	case errors.Is(err, transport.ErrHandshakeFailed):
		if strings.Contains(err.Error(), "密钥不匹配") {
			return StatusKeyMismatch
		}
		return StatusDenied
	default:
		return StatusOffline
	}
}

// onSessionEstablished records a live session with a peer.
func (a *App) onSessionEstablished(peerID string, sess *transport.Session, peer transport.HandshakeInfo) {
	a.mu.Lock()
	// Both nodes may dial each other, so a second session to the same peer
	// is normal. Close the old one instead of leaking its socket and its
	// reader goroutine.
	if old, ok := a.sessions[peerID]; ok && old != sess {
		old.Close()
	}
	a.sessions[peerID] = sess
	if st, ok := a.peers[peerID]; ok {
		st.view.Status = StatusConnected
		st.view.Name = peer.Name
		st.view.Fingerprint = peer.Fingerprint
		st.view.LastSeen = time.Now().UnixMilli()
	} else {
		a.peers[peerID] = &peerState{
			view: PeerView{
				ID:          peerID,
				Name:        peer.Name,
				Platform:    peer.Platform,
				Fingerprint: peer.Fingerprint,
				Status:      StatusConnected,
				LastSeen:    time.Now().UnixMilli(),
			},
		}
	}
	a.mu.Unlock()

	a.store.UpsertPeer(a.ctx, store.Peer{
		ID:          peerID,
		Name:        peer.Name,
		Platform:    peer.Platform,
		Fingerprint: peer.Fingerprint,
		LastSeen:    time.Now().UnixMilli(),
	})
	a.emit(Event{Type: EventConnected, PeerID: peerID})
	go a.readLoop(sess, peerID)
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

// handleInbound deals with a connection arriving from another node.
func (a *App) handleInbound(conn net.Conn) {
	a.mu.RLock()
	sec := a.sec
	a.mu.RUnlock()
	if sec == nil {
		conn.Close()
		return
	}

	// Ask the user for approval, but only for peers they have not approved
	// before. The secret has already been proven by the time approve runs,
	// so a node without the secret never reaches the user.
	approve := func(info transport.HandshakeInfo) (bool, <-chan bool, string) {
		approved, err := a.store.PeerApproved(a.ctx, info.NodeID)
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
			// No GUI yet: refuse rather than silently accept.
			return false, nil, "尚未准备接收消息"
		}

		// Register the answer channel before asking, so that a fast answer
		// from the GUI is not lost.
		result := make(chan bool, 1)
		a.pendingMu.Lock()
		a.pending[info.NodeID] = result
		a.pendingMu.Unlock()

		switch sink(view) {
		case ApprovalAllow:
			a.pendingMu.Lock()
			delete(a.pending, info.NodeID)
			a.pendingMu.Unlock()
			a.store.SetPeerApproved(a.ctx, info.NodeID, true)
			return true, nil, ""
		case ApprovalDeny:
			a.pendingMu.Lock()
			delete(a.pending, info.NodeID)
			a.pendingMu.Unlock()
			return false, nil, "对方拒绝了连接"
		}

		// The handler asked the user. The channel is handed to the
		// transport, which is its only reader: two readers on one channel
		// would race for the answer.
		return false, result, ""
	}

	sess, peer, err := transport.Accept(conn, sec, transport.HandshakeInfo{
		NodeID:   a.nodeID,
		Name:     a.name,
		Platform: hostPlatform(),
	}, approve)
	if err != nil {
		conn.Close()
		return
	}

	a.mu.Lock()
	// Both nodes may dial each other, so a second session to the same peer
	// is normal. Close the old one instead of leaking its socket and its
	// reader goroutine.
	if old, ok := a.sessions[peer.NodeID]; ok && old != sess {
		old.Close()
	}
	a.sessions[peer.NodeID] = sess
	if st, ok := a.peers[peer.NodeID]; ok {
		st.view.Status = StatusConnected
		st.view.Name = peer.Name
		st.view.LastSeen = time.Now().UnixMilli()
	} else {
		a.peers[peer.NodeID] = &peerState{
			view: PeerView{
				ID:       peer.NodeID,
				Name:     peer.Name,
				Platform: peer.Platform,
				Status:   StatusConnected,
				LastSeen: time.Now().UnixMilli(),
			},
		}
	}
	a.mu.Unlock()

	a.store.UpsertPeer(a.ctx, store.Peer{
		ID:       peer.NodeID,
		Name:     peer.Name,
		Platform: peer.Platform,
		LastSeen: time.Now().UnixMilli(),
	})
	a.emit(Event{Type: EventConnected, PeerID: peer.NodeID})
	go a.readLoop(sess, peer.NodeID)
}

// abortPeerFiles discards the unfinished file transfers of a peer.
func (a *App) abortPeerFiles(peerID string) {
	a.fileMu.Lock()
	prefix := peerID + "/"
	var stale []*fileWriter
	for key, w := range a.fileWriters {
		if strings.HasPrefix(key, prefix) {
			stale = append(stale, w)
			delete(a.fileWriters, key)
		}
	}
	a.fileMu.Unlock()
	for _, w := range stale {
		w.abort()
	}
}

// readLoop processes incoming frames until the session ends.
func (a *App) readLoop(sess *transport.Session, peerID string) {
	defer sess.Close()
	defer a.abortPeerFiles(peerID)

	for {
		frame, err := sess.Read()
		if err != nil {
			a.mu.Lock()
			// Only the session that is still registered may change the
			// peer's state. A replaced session must not mark a live peer
			// as offline.
			current := a.sessions[peerID] == sess
			if current {
				delete(a.sessions, peerID)
			}
			if current {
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
		a.handleFrame(sess, peerID, frame)
	}
}

// handleFrame dispatches one incoming frame.
func (a *App) handleFrame(sess *transport.Session, peerID string, frame protocol.Frame) {
	switch frame.Type {
	case protocol.TypeText:
		var payload protocol.TextPayload
		if err := protocol.UnmarshalJSON(frame.Payload, &payload); err != nil {
			return
		}
		a.receiveText(peerID, payload.Text)
	case protocol.TypeImage:
		var payload protocol.ImagePayload
		if err := protocol.UnmarshalJSON(frame.Payload, &payload); err != nil {
			return
		}
		a.receiveImage(peerID, payload)
	case protocol.TypeFileMeta:
		var payload protocol.FileMeta
		if err := protocol.UnmarshalJSON(frame.Payload, &payload); err != nil {
			return
		}
		a.beginFile(peerID, payload)
	case protocol.TypeFileChunk:
		var payload protocol.FileChunk
		if err := protocol.UnmarshalJSON(frame.Payload, &payload); err != nil {
			return
		}
		a.appendFileChunk(peerID, payload)
	case protocol.TypeFileEnd:
		var payload protocol.FileEnd
		if err := protocol.UnmarshalJSON(frame.Payload, &payload); err != nil {
			return
		}
		a.endFile(peerID, payload.ID)
	case protocol.TypePing:
		sess.Write(protocol.Frame{Type: protocol.TypePong})
	}
}

// receiveText stores an incoming text message.
func (a *App) receiveText(peerID, text string) {
	now := time.Now()
	msg := store.Message{
		ID:        transport.RandomID(),
		PeerID:    peerID,
		Direction: store.DirectionIn,
		Kind:      store.KindText,
		Body:      text,
		SentAt:    now.UnixMilli(),
		CreatedAt: now.UnixMilli(),
	}
	a.store.SaveMessage(a.ctx, msg)
	view := messageToView(msg)
	a.emit(Event{Type: EventMessage, PeerID: peerID, Message: &view})
	a.maybeAutoCopy(text)
}

// receiveImage stores an incoming inline image.
func (a *App) receiveImage(peerID string, payload protocol.ImagePayload) {
	now := time.Now()
	path, err := a.store.AttachmentPath(a.peerName(peerID), payload.Name, payload.ID, now)
	if err != nil {
		return
	}
	size, err := store.WriteAttachment(path, payload.Data)
	if err != nil {
		return
	}
	msg := store.Message{
		ID:        transport.RandomID(),
		PeerID:    peerID,
		Direction: store.DirectionIn,
		Kind:      store.KindText,
		Body:      protocol.ImageToken(payload.ID),
		SentAt:    now.UnixMilli(),
		CreatedAt: now.UnixMilli(),
		Files: []store.Attachment{{
			ID:        payload.ID,
			Name:      payload.Name,
			MIME:      payload.MIME,
			Size:      size,
			Path:      path,
			CreatedAt: now.UnixMilli(),
		}},
	}
	a.store.SaveMessage(a.ctx, msg)
	view := messageToView(msg)
	a.emit(Event{Type: EventMessage, PeerID: peerID, Message: &view})
}

// peerName returns a display name for a peer.
func (a *App) peerName(peerID string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if st, ok := a.peers[peerID]; ok && st.view.Name != "" {
		return st.view.Name
	}
	return peerID
}

// fileWriter tracks an in-progress inbound file transfer.
type fileWriter struct {
	path string
	f    *os.File
	meta protocol.FileMeta

	// mu guards nextOffset against concurrent chunks.
	mu sync.Mutex
	// nextOffset is the byte offset the next chunk must start at. The
	// protocol sends chunks strictly in order, so requiring it keeps a
	// peer from leaving holes in the file.
	nextOffset int64
}

// beginFile starts an inbound file transfer.
func (a *App) beginFile(peerID string, meta protocol.FileMeta) {
	if meta.Size > MaxFileSize {
		return
	}
	path, err := a.store.AttachmentPath(a.peerName(peerID), meta.Name, meta.ID, time.Now())
	if err != nil {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		return
	}
	w := &fileWriter{
		path: path,
		f:    f,
		meta: meta,
	}
	a.fileMu.Lock()
	// A second transfer with the same id replaces the first one; the old
	// file is closed so it does not leak.
	if old, ok := a.fileWriters[peerID+"/"+meta.ID]; ok {
		old.abort()
	}
	a.fileWriters[peerID+"/"+meta.ID] = w
	a.fileMu.Unlock()
}

// appendFileChunk writes a chunk of an inbound file.
func (a *App) appendFileChunk(peerID string, chunk protocol.FileChunk) {
	a.fileMu.Lock()
	w := a.fileWriters[peerID+"/"+chunk.ID]
	a.fileMu.Unlock()
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	// The chunk must continue exactly where the last one ended, and must
	// not run past the size the peer declared. Anything else would leave a
	// hole in the file.
	if chunk.Offset != w.nextOffset {
		return
	}
	if chunk.Offset+int64(len(chunk.Data)) > w.meta.Size {
		return
	}
	if _, err := w.f.WriteAt(chunk.Data, chunk.Offset); err != nil {
		return
	}
	w.nextOffset += int64(len(chunk.Data))
}

// abort closes an unfinished transfer and removes its partial file.
func (w *fileWriter) abort() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.f.Close()
	os.Remove(w.path)
}

// endFile completes an inbound file transfer and stores the message.
func (a *App) endFile(peerID, id string) {
	a.fileMu.Lock()
	w := a.fileWriters[peerID+"/"+id]
	delete(a.fileWriters, peerID+"/"+id)
	a.fileMu.Unlock()
	if w == nil {
		return
	}
	w.mu.Lock()
	w.f.Close()
	size := w.nextOffset
	complete := size == w.meta.Size
	w.mu.Unlock()

	if !complete {
		// The peer stopped early; drop the partial file so it does not sit
		// on disk as a broken attachment.
		os.Remove(w.path)
		return
	}

	now := time.Now()
	msg := store.Message{
		ID:        transport.RandomID(),
		PeerID:    peerID,
		Direction: store.DirectionIn,
		Kind:      store.KindFile,
		Body:      w.meta.Name,
		SentAt:    now.UnixMilli(),
		CreatedAt: now.UnixMilli(),
		Files: []store.Attachment{{
			ID:        w.meta.ID,
			Name:      w.meta.Name,
			MIME:      w.meta.MIME,
			Size:      size,
			Path:      w.path,
			CreatedAt: now.UnixMilli(),
		}},
	}
	a.store.SaveMessage(a.ctx, msg)
	view := messageToView(msg)
	a.emit(Event{Type: EventMessage, PeerID: peerID, Message: &view})
}

// maybeAutoCopy copies a received message to the clipboard when the user has
// asked for it.
func (a *App) maybeAutoCopy(text string) {
	if !a.AutoCopyEnabled() || strings.TrimSpace(text) == "" {
		return
	}
	clip.WriteText(a.ctx, text)
}

// messageToView converts a stored message into its GUI view.
func messageToView(m store.Message) MessageView {
	view := MessageView{
		ID:        m.ID,
		PeerID:    m.PeerID,
		Direction: string(m.Direction),
		Kind:      string(m.Kind),
		Body:      m.Body,
		SentAt:    m.SentAt,
		CreatedAt: m.CreatedAt,
	}
	for _, f := range m.Files {
		fv := FileView{
			ID:   f.ID,
			Name: f.Name,
			MIME: f.MIME,
			Size: f.Size,
			Path: f.Path,
		}
		if strings.HasPrefix(f.MIME, "image/") {
			fv.ImageURL = "/attachment/" + f.ID
		}
		view.Files = append(view.Files, fv)
	}
	return view
}

// hostPlatform returns a short platform label.
func hostPlatform() string {
	return runtime.GOOS
}
