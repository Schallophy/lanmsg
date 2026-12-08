// Package tailscale finds lanmsg nodes on a Tailscale network.
//
// mDNS and UDP broadcast both fail there. A Tailscale interface is a
// point-to-point link with a /32 address: it has no broadcast flag, and the
// subnet broadcast of a /32 is the address itself. Multicast is blocked on
// the physical interface by the same reject route. So neither of the LAN
// discovery paths can see a node on the tailnet, even when both machines are
// online and reachable.
//
// What is available is the tailnet's own node list. `tailscale status`
// prints every peer with its address and whether it is online, and the
// addresses are routable from here. Probing those addresses finds a lanmsg
// node the same way typing one in by hand would.
package tailscale

import (
	"context"
	"encoding/json"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Peer is a machine on the tailnet.
type Peer struct {
	// IP is the IPv4 tailnet address, which is what lanmsg dials.
	IP string
	// Host is the machine's name, used as a display name until the
	// handshake supplies the node's own name.
	Host string
	// Online says whether Tailscale considers the peer reachable now.
	Online bool
}

// statusJSON is the shape of `tailscale status --json` that matters here.
type statusJSON struct {
	// Self is this machine.
	Self struct {
		TailscaleIPs []string `json:"TailscaleIPs"`
	} `json:"Self"`
	Peer map[string]struct {
		HostName     string   `json:"HostName"`
		DNSName      string   `json:"DNSName"`
		TailscaleIPs []string `json:"TailscaleIPs"`
		Online       bool     `json:"Online"`
	} `json:"Peer"`
}

// Lookup runs `tailscale status --json` and returns the online peers,
// leaving this machine out.
//
// It returns nothing at all when Tailscale is not installed, not running, or
// not logged in: a machine without Tailscale is not an error, it just has
// nothing to contribute.
func Lookup(ctx context.Context) []Peer {
	cmd := exec.CommandContext(ctx, "tailscale", "status", "--json")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parse(out)
}

// parse reads the status output into peers.
//
// It is separate from Lookup so it can be tested without a running
// Tailscale.
func parse(out []byte) []Peer {
	var st statusJSON
	if err := json.Unmarshal(out, &st); err != nil {
		return nil
	}

	// Skip this machine: its own address is in the list too, and probing
	// yourself is pointless.
	self := map[string]bool{}
	for _, ip := range st.Self.TailscaleIPs {
		self[ip] = true
	}

	var peers []Peer
	for _, p := range st.Peer {
		ip := firstIPv4(p.TailscaleIPs)
		if ip == "" || self[ip] {
			continue
		}
		// Only a peer Tailscale calls online is worth a probe. Probing an
		// offline peer just waits for a timeout.
		if !p.Online {
			continue
		}
		name := p.HostName
		if name == "" {
			// DNSName carries a trailing dot and the tailnet suffix.
			name = strings.TrimSuffix(p.DNSName, ".")
		}
		peers = append(peers, Peer{IP: ip, Host: name, Online: p.Online})
	}
	// A stable order keeps the probe list the same from run to run.
	sort.Slice(peers, func(i, j int) bool { return peers[i].IP < peers[j].IP })
	return peers
}

// firstIPv4 returns the first IPv4 address in a Tailscale address list.
//
// A tailnet gives every node a 100.x IPv4 address and an fd7a: IPv6 one.
// Only the IPv4 is dialled here, because that is the address the LAN paths
// already use and the one a person would type.
func firstIPv4(ips []string) string {
	for _, ip := range ips {
		if !strings.Contains(ip, ":") {
			return ip
		}
	}
	return ""
}

// ProbeTimeout is how long one address is given to answer.
//
// A machine on the tailnet that does not run lanmsg simply refuses or times
// out; a short timeout keeps a tailnet full of other machines from making
// discovery slow.
const ProbeTimeout = 2 * time.Second
