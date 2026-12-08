package tailscale

import "testing"

// TestParseReadsTheOnlinePeers checks the status parsing.
//
// The shape is taken from a real `tailscale status --json`: peers are keyed
// by a node id, each with a host name and a list holding both a 100.x IPv4
// address and an fd7a: IPv6 one.
func TestParseReadsTheOnlinePeers(t *testing.T) {
	const status = `{
  "Self": {
    "HostName": "my-mac",
    "TailscaleIPs": ["100.124.158.47", "fd7a:115c:a1e0::e631:9e30"]
  },
  "Peer": {
    "nodeA": {
      "HostName": "win-dev",
      "DNSName": "win-dev.tail1234.ts.net.",
      "TailscaleIPs": ["100.113.32.58", "fd7a:115c:a1e0::e631:9e31"],
      "Online": true
    },
    "nodeB": {
      "HostName": "phone",
      "DNSName": "phone.tail1234.ts.net.",
      "TailscaleIPs": ["100.70.153.89"],
      "Online": false
    },
    "nodeC": {
      "HostName": "my-mac",
      "TailscaleIPs": ["100.124.158.47"],
      "Online": true
    }
  }
}`

	peers := parse([]byte(status))
	if len(peers) != 1 {
		t.Fatalf("%d peers, want 1 (only the online, non-self one): %+v", len(peers), peers)
	}
	p := peers[0]
	if p.IP != "100.113.32.58" {
		t.Errorf("IP = %q, want the IPv4 address", p.IP)
	}
	if p.Host != "win-dev" {
		t.Errorf("Host = %q", p.Host)
	}
	if !p.Online {
		t.Error("the peer should be online")
	}
}

// TestParseFallsBackToDNSName checks the name when HostName is empty.
func TestParseFallsBackToDNSName(t *testing.T) {
	const status = `{
  "Self": {"TailscaleIPs": ["100.0.0.1"]},
  "Peer": {"n": {
    "HostName": "",
    "DNSName": "box.tail1234.ts.net.",
    "TailscaleIPs": ["100.0.0.2"],
    "Online": true
  }}
}`
	peers := parse([]byte(status))
	if len(peers) != 1 {
		t.Fatalf("%d peers", len(peers))
	}
	if peers[0].Host != "box.tail1234.ts.net" {
		t.Errorf("Host = %q, want the DNS name without its trailing dot", peers[0].Host)
	}
}

// TestParseSkipsPeersWithNoIPv4 checks that an IPv6-only peer is left out:
// lanmsg dials the 100.x address.
func TestParseSkipsPeersWithNoIPv4(t *testing.T) {
	const status = `{
  "Self": {"TailscaleIPs": []},
  "Peer": {"n": {
    "HostName": "v6only",
    "TailscaleIPs": ["fd7a:115c:a1e0::1"],
    "Online": true
  }}
}`
	if peers := parse([]byte(status)); len(peers) != 0 {
		t.Fatalf("%d peers, want none: %+v", len(peers), peers)
	}
}

// TestParseSurvivesGarbage checks that output that is not the expected JSON
// yields nothing rather than a panic: Tailscale may not be installed, and a
// half-written status should not take the app down.
func TestParseSurvivesGarbage(t *testing.T) {
	for _, in := range []string{"", "not json", "{}", `{"Peer": null}`} {
		if peers := parse([]byte(in)); len(peers) != 0 {
			t.Errorf("parse(%q) = %+v, want none", in, peers)
		}
	}
}

// TestParseIsStable checks the ordering, so the probe list does not shuffle
// between runs.
func TestParseIsStable(t *testing.T) {
	const status = `{
  "Self": {"TailscaleIPs": []},
  "Peer": {
    "b": {"HostName": "b", "TailscaleIPs": ["100.0.0.9"], "Online": true},
    "a": {"HostName": "a", "TailscaleIPs": ["100.0.0.2"], "Online": true},
    "c": {"HostName": "c", "TailscaleIPs": ["100.0.0.5"], "Online": true}
  }
}`
	peers := parse([]byte(status))
	if len(peers) != 3 {
		t.Fatalf("%d peers", len(peers))
	}
	for i := 1; i < len(peers); i++ {
		if peers[i-1].IP > peers[i].IP {
			t.Fatalf("not sorted by address: %+v", peers)
		}
	}
}
