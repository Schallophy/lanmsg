package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net"
	"testing"
	"time"

	"lanmsg/internal/secret"
	"lanmsg/internal/transport"
)

// newTestSecret creates a shared secret for tests.
func newTestSecret(t *testing.T) *secret.Secret {
	t.Helper()
	s, err := secret.New()
	if err != nil {
		t.Fatalf("secret.New: %v", err)
	}
	return s
}

// setSecret installs a shared secret on the app.
func (a *App) setSecret(s *secret.Secret) {
	a.mu.Lock()
	a.sec = s
	a.mu.Unlock()
}

// mustListen opens a TCP listener on a random port.
func mustListen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// netDial opens a plain TCP connection.
func netDial(addr string) (net.Conn, error) {
	return net.Dial("tcp", addr)
}

// dialTestPeer connects to a peer address and completes the handshake.
func (a *App) dialTestPeer(addr string) error {
	a.mu.RLock()
	sec := a.sec
	a.mu.RUnlock()
	if sec == nil {
		return ErrNoSecret
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	sess, peer, err := transport.Dial(ctx, addr, sec, transport.HandshakeInfo{
		NodeID:   a.nodeID,
		Name:     a.name,
		Platform: hostPlatform(),
	}, nil)
	if err != nil {
		return err
	}
	// The session is owned by the app from here on.

	a.mu.Lock()
	a.sessions[peer.NodeID] = sess
	if st, ok := a.peers[peer.NodeID]; ok {
		st.view.Status = StatusConnected
		st.view.Name = peer.Name
	} else {
		a.peers[peer.NodeID] = &peerState{
			view: PeerView{
				ID:     peer.NodeID,
				Name:   peer.Name,
				Status: StatusConnected,
			},
		}
	}
	a.mu.Unlock()

	go a.readLoop(sess, peer.NodeID)
	return nil
}

// makePNG builds a tiny valid PNG image.
func makePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 60), G: uint8(y * 60), B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}
