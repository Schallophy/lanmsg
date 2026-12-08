package app

import (
	"testing"

	"lanmsg/internal/store"
)

// TestNewInitialisesEveryMap checks that the constructor fills in the maps.
//
// A nil map is not a compile error: writing to one panics at run time, and
// the panic lands in whichever goroutine happens to touch it first. Losing
// one initialiser while editing cost a crash in the pairing path.
func TestNewInitialisesEveryMap(t *testing.T) {
	st, err := store.OpenAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	a, err := New(Options{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	if a.peers == nil {
		t.Error("peers is nil")
	}
	if a.sessions == nil {
		t.Error("sessions is nil")
	}
	if a.outbox == nil {
		t.Error("outbox is nil")
	}
	if a.dialing == nil {
		t.Error("dialing is nil")
	}
	if a.pairing == nil {
		t.Error("pairing is nil")
	}
	if a.pending == nil {
		t.Error("pending is nil")
	}
}
