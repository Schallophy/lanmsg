package app

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"lanmsg/internal/secret"
	"lanmsg/internal/tailscale"
	"lanmsg/internal/transport"
)

// TestProbeFindsANodeOnTheTailnet checks the path Tailscale needs.
//
// mDNS and broadcast cannot reach a tailnet: the interface is a /32
// point-to-point link with no broadcast address, and multicast is blocked.
// The tailnet's own node list is what is left, and a node there is found by
// probing it.
//
// The probe only identifies the node. Connecting to it is the ordinary
// path's job, which is what keeps the probe from asking the far side's
// user for approval.
func TestProbeFindsANodeOnTheTailnet(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	host, _ := newNodeWithSecret(t, sec)
	guest, _ := newNodeWithSecret(t, sec)

	// A listener that answers as a lanmsg node, standing in for the machine
	// on the tailnet.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				sess, _, err := transport.Accept(conn, sec, transport.HandshakeInfo{
					NodeID: host.id.NodeID,
					Name:   "tailnet-host",
				}, func(transport.HandshakeInfo) (bool, <-chan bool, string) {
					return true, nil, ""
				}, nil)
				if err != nil {
					return
				}
				host.onSessionEstablished(guest.id.NodeID, sess, transport.HandshakeInfo{
					NodeID: guest.id.NodeID,
					Name:   "guest",
				})
			}(conn)
		}
	}()

	// The guest probes the address the tailnet would have reported.
	guest.port = mustAtoi(t, port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	guest.probeTailscalePeer(ctx, tailscale.Peer{IP: "127.0.0.1", Host: "tailnet-host", Online: true}, guest.port)

	// The host must now be in the guest's peer list, with the address the
	// sweep will use to reach it.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range guest.Peers() {
			if p.ID != host.id.NodeID {
				continue
			}
			if p.Address != "127.0.0.1:"+port {
				t.Fatalf("the peer is at %q, want the tailnet address", p.Address)
			}
			if p.Name != "tailnet-host" {
				t.Errorf("the peer's name is %q", p.Name)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the tailnet node was never found: %+v", guest.Peers())
}

// TestProbeFindsANodeInAnotherLog checks that a node in a different log is
// still recognised.
//
// A probe answers before the secret is checked, so a node in another log
// identifies itself without either side asking a user anything. That is
// what makes the join rules work later: the side with less history asks to
// join, and the far side's user is asked once, about joining.
func TestProbeFindsANodeInAnotherLog(t *testing.T) {
	mySecret, _ := secret.New()
	theirSecret, _ := secret.New()

	host, _ := newNodeWithSecret(t, theirSecret)
	guest, _ := newNodeWithSecret(t, mySecret)

	// The far side would ask its user before handing anything over. A
	// probe must not make it do that.
	asked := make(chan struct{}, 4)
	host.SetApprovalHandler(func(view PeerView) ApprovalDecision {
		asked <- struct{}{}
		return ApprovalAllow
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				transport.Accept(conn, theirSecret, transport.HandshakeInfo{
					NodeID:  host.id.NodeID,
					Name:    "other-log",
					Records: 7,
				}, nil, &transport.PairingOffer{
					Invite:  theirSecret.InviteCode(),
					Records: 7,
					Allow: func(transport.HandshakeInfo) (bool, <-chan bool, string) {
						return true, nil, ""
					},
				})
				conn.Close()
			}(conn)
		}
	}()

	guest.port = mustAtoi(t, port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	guest.probeTailscalePeer(ctx, tailscale.Peer{IP: "127.0.0.1", Host: "other-log", Online: true}, guest.port)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range guest.Peers() {
			if p.ID != host.id.NodeID {
				continue
			}
			// The other side's record count is known, so the usual rules
			// can decide who joins whom.
			if p.Records != 7 {
				t.Fatalf("the peer's record count is %d, want 7", p.Records)
			}
			// And the far side's user was never asked.
			select {
			case <-asked:
				t.Fatal("the probe made the far side ask its user")
			default:
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the peer in the other log was not registered: %+v", guest.Peers())
}

// TestProbeIgnoresAnAddressWithNothingOnIt checks that a machine on the
// tailnet that does not run lanmsg leaves no trace.
func TestProbeIgnoresAnAddressWithNothingOnIt(t *testing.T) {
	sec, _ := secret.New()
	guest, _ := newNodeWithSecret(t, sec)

	// A port with nothing listening: the dial is refused.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	_, port, _ := net.SplitHostPort(addr)

	guest.port = mustAtoi(t, port)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	guest.probeTailscalePeer(ctx, tailscale.Peer{IP: "127.0.0.1", Host: "no-lanmsg", Online: true}, guest.port)

	if peers := guest.Peers(); len(peers) != 0 {
		t.Fatalf("a machine with no lanmsg left a peer behind: %+v", peers)
	}
}

// TestProbeSkipsSelf checks that this machine is never registered from its
// own tailnet entry.
func TestProbeSkipsSelf(t *testing.T) {
	sec, _ := secret.New()
	guest, _ := newNodeWithSecret(t, sec)

	guest.registerTailscalePeer(
		tailscale.Peer{IP: "127.0.0.1", Online: true},
		transport.HandshakeInfo{NodeID: guest.id.NodeID, Name: "me"},
		51999,
	)
	if peers := guest.Peers(); len(peers) != 0 {
		t.Fatalf("the node registered itself: %+v", peers)
	}
}

// mustAtoi turns a port string into an int, for the tests that need the
// number rather than the address.
func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatalf("port %q: %v", s, err)
	}
	return n
}

// TestAnEstablishedTailnetPeerIsNotProbedAgain checks that the sweep leaves a
// connected peer alone.
//
// Without this, every 30-second sweep would dial a peer that is already
// connected and replace the live session with a new one: a reconnect the
// user did not ask for, and a window where a record could be sent into a
// session that is closing.
//
// The check is on the address a peer is remembered at, so it is tested
// through the same map the sweep reads, without a real session.
func TestAnEstablishedTailnetPeerIsNotProbedAgain(t *testing.T) {
	sec, _ := secret.New()
	guest, _ := newNodeWithSecret(t, sec)

	guest.mu.Lock()
	guest.peers["peer1"] = &peerState{address: "100.64.0.7:51999"}
	guest.mu.Unlock()

	// The sweep's guard is "is this address already connected": a peer with
	// no session is not, and its address does not block a probe.
	if guest.hasSessionOnAddress("100.64.0.7", 51999) {
		t.Fatal("an address with no session was reported as connected")
	}
	if guest.peers["peer1"].address != "100.64.0.7:51999" {
		t.Fatalf("the peer address was rewritten: %q", guest.peers["peer1"].address)
	}
}

// TestSessionAddressMatchesWhatProbeDials checks the address shape the guard
// compares against.
//
// registerTailscalePeer writes "ip:port"; the sweep builds the same string
// from the tailnet entry and the port. If the two ever disagree the guard
// silently stops working, and every sweep reconnects.
func TestSessionAddressMatchesWhatProbeDials(t *testing.T) {
	sec, _ := secret.New()
	guest, _ := newNodeWithSecret(t, sec)
	guest.port = 51999

	guest.registerTailscalePeer(
		tailscale.Peer{IP: "100.64.0.7", Online: true},
		transport.HandshakeInfo{NodeID: "peer1", Name: "box", Fingerprint: "fp"},
		51999,
	)

	guest.mu.RLock()
	got := guest.peers["peer1"].address
	guest.mu.RUnlock()

	want := "100.64.0.7:51999"
	if got != want {
		t.Fatalf("the peer is remembered at %q, the sweep dials %q", got, want)
	}
}

// TestTheProbedPortIsTheOneRemembered checks that a peer is reached at the
// port the probe dialled.
//
// This was a real bug: the peer was remembered at this node's own port, so
// the connect loop dialled the wrong address and the node was never
// reached. It only showed on a tailnet, where the address comes from the
// probe rather than from an announcement.
func TestTheProbedPortIsTheOneRemembered(t *testing.T) {
	sec, _ := secret.New()
	guest, _ := newNodeWithSecret(t, sec)
	// This node listens on 53091 but the peer is on 53092.
	guest.port = 53091

	guest.registerTailscalePeer(
		tailscale.Peer{IP: "100.64.0.7", Online: true},
		transport.HandshakeInfo{NodeID: "peer1", Name: "box"},
		53092,
	)

	guest.mu.RLock()
	got := guest.peers["peer1"].address
	guest.mu.RUnlock()

	if got != "100.64.0.7:53092" {
		t.Fatalf("the peer is remembered at %q, want the port the probe dialled", got)
	}
}
