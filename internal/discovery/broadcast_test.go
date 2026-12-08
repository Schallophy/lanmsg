package discovery

import (
	"context"
	"testing"
	"time"
)

// TestBroadcastFindsAnotherNode checks the fallback that exists because
// multicast is not always available.
//
// Two broadcasters on the same machine have to find each other: a subnet
// broadcast loops back, which is exactly the property that makes it work on
// a network where the multicast route is rejected.
func TestBroadcastFindsAnotherNode(t *testing.T) {
	type found struct {
		peer Peer
	}

	aliceCh := make(chan found, 4)
	bobCh := make(chan found, 4)

	alice, err := newBroadcaster(broadcastMessage{
		Kind: "hello", ID: "alice", Name: "NodeA", Fingerprint: "aaaa", Port: 51999, Version: 1,
	}, func(p Peer, appeared bool) {
		if appeared {
			select {
			case aliceCh <- found{p}:
			default:
			}
		}
	})
	if err != nil {
		t.Fatalf("alice: %v", err)
	}
	defer alice.close()

	bob, err := newBroadcaster(broadcastMessage{
		Kind: "hello", ID: "bob", Name: "NodeB", Fingerprint: "bbbb", Port: 51998, Version: 1,
	}, func(p Peer, appeared bool) {
		if appeared {
			select {
			case bobCh <- found{p}:
			default:
			}
		}
	})
	if err != nil {
		t.Fatalf("bob: %v", err)
	}
	defer bob.close()

	// Both announce every few seconds; wait for the first round.
	deadline := time.Now().Add(12 * time.Second)
	var bobSawAlice, aliceSawBob bool
	for time.Now().Before(deadline) && !(bobSawAlice && aliceSawBob) {
		select {
		case f := <-bobCh:
			if f.peer.ID == "alice" {
				bobSawAlice = true
				if f.peer.Name != "NodeA" {
					t.Errorf("name = %q", f.peer.Name)
				}
				if f.peer.Port != 51999 {
					t.Errorf("port = %d", f.peer.Port)
				}
				if f.peer.Address() == "" {
					t.Error("no dial address")
				}
			}
		case f := <-aliceCh:
			if f.peer.ID == "bob" {
				aliceSawBob = true
			}
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !bobSawAlice {
		t.Error("bob never found alice over broadcast")
	}
	if !aliceSawBob {
		t.Error("alice never found bob over broadcast")
	}
}

// TestBroadcastIgnoresItself checks that a node does not report hearing its
// own announcement.
func TestBroadcastIgnoresItself(t *testing.T) {
	got := make(chan Peer, 16)
	b, err := newBroadcaster(broadcastMessage{
		Kind: "hello", ID: "self", Name: "Me", Port: 51999, Version: 1,
	}, func(p Peer, appeared bool) {
		select {
		case got <- p:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()

	// Another node's announcements may arrive from a test running in
	// parallel, so only the node's own id counts.
	deadline := time.After(5 * time.Second)
	for {
		select {
		case p := <-got:
			if p.ID == "self" {
				t.Fatalf("heard itself as %q", p.ID)
			}
		case <-deadline:
			return
		}
	}
}

// TestBroadcastTargetsAreSubnetAddresses checks that the broadcast goes to
// each interface's subnet address rather than 255.255.255.255.
//
// The limited broadcast is blocked by the same reject route that blocks
// multicast, so it cannot be used here.
func TestBroadcastTargetsAreSubnetAddresses(t *testing.T) {
	for _, dst := range broadcastTargets() {
		if dst.IP.String() == "255.255.255.255" {
			t.Error("the limited broadcast is used, which is rejected on some networks")
		}
		if dst.Port != BroadcastPort {
			t.Errorf("port = %d, want %d", dst.Port, BroadcastPort)
		}
	}
}

var _ = context.Background

// TestBroadcastCarriesAChangedFingerprint checks that a node which generates
// a key starts announcing it.
//
// The announcement was fixed at startup, so a node that generated a secret
// afterwards kept advertising no fingerprint. Every peer read that as "this
// node has no secret, so it cannot hand one out", and the node stayed
// unpairable until it was restarted.
func TestBroadcastCarriesAChangedFingerprint(t *testing.T) {
	heard := make(chan string, 8)
	listener, err := newBroadcaster(broadcastMessage{
		Kind: "hello", ID: "listener", Name: "L", Port: 51999, Version: 1,
	}, func(p Peer, appeared bool) {
		if p.ID == "speaker" {
			select {
			case heard <- p.Fingerprint:
			default:
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.close()

	speaker, err := newBroadcaster(broadcastMessage{
		Kind: "hello", ID: "speaker", Name: "S", Port: 51998, Version: 1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer speaker.close()

	// The speaker generates a key after it started.
	speaker.setFingerprint("abcd1234")

	deadline := time.After(12 * time.Second)
	for {
		select {
		case fp := <-heard:
			if fp == "abcd1234" {
				return
			}
		case <-deadline:
			t.Fatal("the changed fingerprint was never announced")
		}
	}
}
