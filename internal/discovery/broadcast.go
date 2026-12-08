package discovery

import (
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

// BroadcastPort is the UDP port the broadcast discovery listens on.
//
// It is separate from mDNS's 5353 so that the two never fight over a socket,
// and so that a firewall rule for one does not have to cover the other.
const BroadcastPort = 51998

// Broadcast interval and timeout.
const (
	// announceInterval is how often a node says who it is.
	announceInterval = 3 * time.Second
	// peerTimeout is how long a node is remembered without hearing from it.
	peerTimeout = 30 * time.Second
)

// broadcastMessage is what travels over the broadcast socket.
//
// It is plain JSON: there is nothing secret in it. The fingerprint is a
// short digest of the shared secret, which is what mDNS publishes too, and
// the actual secret never leaves the node.
type broadcastMessage struct {
	Kind        string `json:"kind"` // "hello"
	ID          string `json:"id"`
	Name        string `json:"name"`
	Platform    string `json:"platform"`
	Fingerprint string `json:"fp"`
	Port        int    `json:"port"`
	Version     int    `json:"v"`
	// Records is how many records the sender holds.
	//
	// No omitempty: zero is a real answer, and a receiver has to be able to
	// tell "this node has nothing" from "this node did not say".
	Records int `json:"records"`
}

// broadcaster finds peers over UDP broadcast.
//
// It exists because multicast is not always available: a Tailscale network
// extension installs a reject route for 224.0.0.0/4 on the physical
// interface, and some networks drop multicast outright. A subnet broadcast
// goes through in both of those cases, so this is the fallback that keeps
// discovery working.
type broadcaster struct {
	mu     sync.Mutex
	conn   *net.UDPConn
	closed bool
	cancel chan struct{}

	// me is what this node announces.
	me broadcastMessage

	onChange func(Peer, bool)
	// peers tracks what was heard, so that a node is only reported once.
	peers map[string]time.Time
}

// newBroadcaster opens the broadcast socket and starts announcing.
func newBroadcaster(me broadcastMessage, onChange func(Peer, bool)) (*broadcaster, error) {
	// Two nodes on one machine, and any other process listening for
	// announcements, must be able to share the port.
	pc, err := listenSharedUDP(BroadcastPort)
	if err != nil {
		return nil, fmt.Errorf("discovery: broadcast listen: %w", err)
	}
	conn, ok := pc.(*net.UDPConn)
	if !ok {
		pc.Close()
		return nil, fmt.Errorf("discovery: broadcast listen: not a UDP socket")
	}
	if err := conn.SetReadBuffer(64 << 10); err != nil {
		conn.Close()
		return nil, fmt.Errorf("discovery: broadcast buffer: %w", err)
	}

	b := &broadcaster{
		conn:     conn,
		cancel:   make(chan struct{}),
		me:       me,
		onChange: onChange,
		peers:    map[string]time.Time{},
	}
	go b.announceLoop()
	go b.readLoop()
	return b, nil
}

// setFingerprint changes the fingerprint this node announces.
func (b *broadcaster) setFingerprint(fp string) {
	b.mu.Lock()
	b.me.Fingerprint = fp
	b.mu.Unlock()
}

// close stops the broadcaster.
func (b *broadcaster) close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	close(b.cancel)
	b.mu.Unlock()
	return b.conn.Close()
}

// announceLoop says who this node is, every few seconds.
//
// Announcing repeatedly rather than once means a node that starts later, or
// one that missed a packet, still finds the others.
func (b *broadcaster) announceLoop() {
	ticker := time.NewTicker(announceInterval)
	defer ticker.Stop()

	b.announce()
	for {
		select {
		case <-b.cancel:
			return
		case <-ticker.C:
			b.announce()
		}
	}
}

// announce sends one broadcast to every interface's subnet address.
func (b *broadcaster) announce() {
	b.mu.Lock()
	me := b.me
	b.mu.Unlock()

	payload, err := json.Marshal(me)
	if err != nil {
		return
	}
	for _, dst := range broadcastTargets() {
		b.conn.WriteToUDP(payload, dst)
	}
}

// readLoop collects what other nodes announce.
func (b *broadcaster) readLoop() {
	buf := make([]byte, 8<<10)
	for {
		n, addr, err := b.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-b.cancel:
				return
			default:
				continue
			}
		}
		b.handle(buf[:n], addr)
	}
}

// handle processes one received announcement.
func (b *broadcaster) handle(data []byte, from *net.UDPAddr) {
	var m broadcastMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return
	}
	if m.Kind != "hello" || m.ID == "" || m.ID == b.me.ID {
		return
	}

	// The address to dial is where the packet came from, not what the
	// sender claims: a node behind a NAT or with several interfaces would
	// otherwise advertise an address that does not work.
	addr := from.IP.String()
	peer := Peer{
		ID:          m.ID,
		Name:        m.Name,
		Platform:    m.Platform,
		Fingerprint: m.Fingerprint,
		Version:     m.Version,
		Addresses:   []string{addr},
		Port:        m.Port,
		Records:     m.Records,
		LastSeen:    time.Now(),
	}

	b.mu.Lock()
	_, known := b.peers[m.ID]
	b.peers[m.ID] = time.Now()
	cb := b.onChange
	b.mu.Unlock()

	if cb != nil && !known {
		cb(peer, true)
	}
}

// broadcastTargets returns the subnet broadcast address of every up,
// broadcast-capable IPv4 interface.
//
// A single "255.255.255.255" does not work here: the reject route that
// blocks multicast also blocks the limited broadcast, so the subnet address
// has to be computed per interface.
func broadcastTargets() []*net.UDPAddr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []*net.UDPAddr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil {
				continue
			}
			mask := net.IP(ipnet.Mask).To4()
			if mask == nil {
				continue
			}
			bcast := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				bcast[i] = ip4[i] | ^mask[i]
			}
			out = append(out, &net.UDPAddr{IP: bcast, Port: BroadcastPort})
		}
	}
	return out
}

// setRecordCount changes how many records this node announces.
func (b *broadcaster) setRecordCount(n int) {
	b.mu.Lock()
	b.me.Records = n
	b.mu.Unlock()
}
