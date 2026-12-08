// Package discovery advertises this node on the LAN and finds other nodes.
//
// Two transports run at once:
//
//   - mDNS (DNS-SD), the standard way, which works on most networks.
//   - UDP subnet broadcast, for the networks where multicast is dropped.
//     A Tailscale network extension, for one, installs a reject route for
//     224.0.0.0/4 on the physical interface, and some Wi-Fi networks block
//     multicast outright; a subnet broadcast still gets through.
//
// Either one finding a peer is enough. A peer found by both is reported
// once.
//
// There is no pairing step: every node that runs lanmsg announces itself,
// and any node that holds the same shared secret can connect.
//
// The shared secret is what makes an announced node trustworthy. The
// fingerprint is published in the TXT record so that a node can tell a
// peer with a matching secret from one with a different one, and refuse the
// connection before the user is even asked.
package discovery

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
)

// ServiceType is the DNS-SD service type lanmsg nodes advertise.
const ServiceType = "_lanmsg._tcp"

// Domain is the DNS-SD domain used for lanmsg.
const Domain = "local."

// TXT record keys.
const (
	TXTNodeID      = "id"
	TXTName        = "name"
	TXTPlatform    = "platform"
	TXTPort        = "port"
	TXTVersion     = "v"
	TXTFingerprint = "fp"
)

// Peer is a discovered node.
type Peer struct {
	ID          string
	Name        string
	Platform    string
	Fingerprint string
	Version     int
	Addresses   []string
	Port        int

	// Records is how many records the peer announced.
	Records int
	// LastSeen is the time the peer was last observed.
	LastSeen time.Time
}

// Address returns the peer's preferred dial address.
func (p Peer) Address() string {
	if len(p.Addresses) == 0 {
		return ""
	}
	return net.JoinHostPort(p.Addresses[0], strconv.Itoa(p.Port))
}

// Discoverer advertises this node and watches for others.
type Discoverer struct {
	mu       sync.Mutex
	server   *zeroconf.Server
	cast     *broadcaster
	peers    map[string]Peer
	onChange func(Peer, bool) // peer, appeared
	cancel   context.CancelFunc
	closed   bool
}

// New creates a Discoverer that announces this node under the given identity.
func New(nodeID, name, platform, fingerprint string, port int, version int) (*Discoverer, error) {
	d := &Discoverer{peers: map[string]Peer{}}
	txt := []string{
		TXTNodeID + "=" + nodeID,
		TXTName + "=" + name,
		TXTPlatform + "=" + platform,
		TXTPort + "=" + strconv.Itoa(port),
		TXTVersion + "=" + strconv.Itoa(version),
		TXTFingerprint + "=" + fingerprint,
	}
	// Passing nil interfaces lets zeroconf use every usable interface.
	server, err := zeroconf.Register(
		nodeID,
		ServiceType,
		Domain,
		port,
		txt,
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("discovery: register: %w", err)
	}
	d.server = server

	// The broadcast fallback. It is allowed to fail: a node with no usable
	// broadcast interface still has mDNS.
	if b, err := newBroadcaster(broadcastMessage{
		Kind:        "hello",
		ID:          nodeID,
		Name:        name,
		Platform:    platform,
		Fingerprint: fingerprint,
		Port:        port,
		Version:     version,
	}, nil); err == nil {
		d.cast = b
	}
	return d, nil
}

// SetFingerprint updates the fingerprint this node advertises.
//
// The fingerprint is a digest of the shared secret, so it changes when the
// user generates a new one. Without this the node keeps announcing the value
// it started with, and every other node sees a peer with no secret.
//
// mDNS cannot be changed after registration, so a changed fingerprint is
// carried by the broadcast transport. The mDNS record keeps the old value
// until the next restart; the broadcast one is what matters, because it is
// what a peer reads to decide whether this node can hand out an invite.
func (d *Discoverer) SetFingerprint(fp string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cast != nil {
		d.cast.setFingerprint(fp)
	}
}

// Browse starts looking for other lanmsg nodes.
//
// The callback fires with appeared=true for a newly seen peer.
//
// Browse must be called at most once. The returned function stops browsing.
func (d *Discoverer) Browse(ctx context.Context, onChange func(Peer, bool)) func() {
	d.mu.Lock()
	d.onChange = onChange
	if d.cast != nil {
		d.cast.onChange = onChange
	}
	d.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	entries := make(chan *zeroconf.ServiceEntry, 32)
	browseCtx, cancel := context.WithCancel(ctx)

	resolver, err := zeroconf.NewResolver()
	if err != nil {
		cancel()
		return func() {}
	}

	go func() {
		for entry := range entries {
			p, ok := entryToPeer(entry)
			if !ok {
				continue
			}
			d.mu.Lock()
			_, known := d.peers[p.ID]
			d.peers[p.ID] = p
			cb := d.onChange
			d.mu.Unlock()
			if cb != nil && !known {
				cb(p, true)
			}
		}
	}()

	// Browse returns as soon as the query has been sent; the resolver keeps
	// browsing in the background until the context is cancelled. Cancelling
	// here would stop the browse immediately.
	go func() {
		resolver.Browse(browseCtx, ServiceType, Domain, entries)
	}()

	d.mu.Lock()
	d.cancel = cancel
	d.mu.Unlock()

	// The entries channel is closed by zeroconf's own main loop when the
	// browse context ends; closing it here as well would panic.
	return cancel
}

// entryToPeer converts a DNS-SD entry into a Peer.
func entryToPeer(entry *zeroconf.ServiceEntry) (Peer, bool) {
	if entry == nil {
		return Peer{}, false
	}
	p := Peer{
		Name:      entry.Instance,
		Addresses: ipStrings(entry.AddrIPv4),
		Port:      entry.Port,
		LastSeen:  time.Now(),
	}
	if len(p.Addresses) == 0 {
		p.Addresses = ipStrings(entry.AddrIPv6)
	}
	for _, txt := range entry.Text {
		switch {
		case strings.HasPrefix(txt, TXTNodeID+"="):
			p.ID = strings.TrimPrefix(txt, TXTNodeID+"=")
		case strings.HasPrefix(txt, TXTName+"="):
			p.Name = unescapeDNS(strings.TrimPrefix(txt, TXTName+"="))
		case strings.HasPrefix(txt, TXTPlatform+"="):
			p.Platform = strings.TrimPrefix(txt, TXTPlatform+"=")
		case strings.HasPrefix(txt, TXTPort+"="):
			if v, err := strconv.Atoi(strings.TrimPrefix(txt, TXTPort+"=")); err == nil {
				p.Port = v
			}
		case strings.HasPrefix(txt, TXTVersion+"="):
			if v, err := strconv.Atoi(strings.TrimPrefix(txt, TXTVersion+"=")); err == nil {
				p.Version = v
			}
		case strings.HasPrefix(txt, TXTFingerprint+"="):
			p.Fingerprint = strings.TrimPrefix(txt, TXTFingerprint+"=")
		}
	}
	if p.ID == "" {
		return Peer{}, false
	}
	return p, true
}

// ipStrings converts IP addresses to strings.
func ipStrings(ips []net.IP) []string {
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		if ip == nil {
			continue
		}
		out = append(out, ip.String())
	}
	return out
}

// unescapeDNS decodes the escapes that DNS-SD puts into a TXT record.
//
// A name with non-ASCII characters is transmitted with each byte written
// as a backslash followed by three digits, so "Schallophy的MacBook" arrives
// as "Schallophy\231\154\132MacBook".
func unescapeDNS(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+3 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		d0, d1, d2 := s[i+1], s[i+2], s[i+3]
		if d0 < '0' || d0 > '9' || d1 < '0' || d1 > '9' || d2 < '0' || d2 > '9' {
			b.WriteByte(s[i])
			continue
		}
		b.WriteByte(byte((d0-'0')*100 + (d1-'0')*10 + (d2 - '0')))
		i += 3
	}
	return b.String()
}

// Peers returns the currently known peers.
func (d *Discoverer) Peers() []Peer {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Peer, 0, len(d.peers))
	for _, p := range d.peers {
		out = append(out, p)
	}
	return out
}

// Close stops advertising and browsing.
func (d *Discoverer) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	server := d.server
	cancel := d.cancel
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if server != nil {
		server.Shutdown()
	}
	if cast := d.cast; cast != nil {
		cast.close()
	}
	return nil
}

// SetRecordCount updates how many records this node announces.
//
// It changes as the log grows, and the far side uses it to decide which log
// is the older one when two different keys meet.
func (d *Discoverer) SetRecordCount(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cast != nil {
		d.cast.setRecordCount(n)
	}
}
