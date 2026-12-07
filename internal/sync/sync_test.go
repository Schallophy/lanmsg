package sync

import (
	"context"
	"testing"

	"lanmsg/internal/identity"
	"lanmsg/internal/log"
	"lanmsg/internal/record"
	"lanmsg/internal/store"
)

// collector collects the messages a node sends.
type collector struct {
	messages []Message
}

func (c *collector) Send(ctx context.Context, msg Message) error {
	c.messages = append(c.messages, msg)
	return nil
}

// last returns the most recent message.
func (c *collector) last() Message {
	if len(c.messages) == 0 {
		return Message{}
	}
	return c.messages[len(c.messages)-1]
}

func newNode(t *testing.T) (*log.Service, *store.Store, *identity.Identity) {
	t.Helper()
	st, err := store.OpenAt(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	id, err := identity.New()
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	svc, err := log.New(log.Options{Store: st, Identity: id})
	if err != nil {
		t.Fatalf("new log: %v", err)
	}
	return svc, st, id
}

func TestTwoNodesExchangeRecords(t *testing.T) {
	ctx := context.Background()
	alice, aliceStore, _ := newNode(t)
	bob, bobStore, _ := newNode(t)

	// Alice writes something.
	written, err := alice.Write(ctx, record.KindText, []byte("hello from alice"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Alice says hello to Bob.
	aliceSync := New(aliceStore)
	bobSync := New(bobStore)

	hello, err := aliceSync.Hello(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Bob answers: he asks for what he is missing and sends what Alice
	// is missing.
	out := &collector{}
	if _, err := bobSync.Handle(ctx, hello, out); err != nil {
		t.Fatalf("handle: %v", err)
	}

	// Bob asked for Alice's record.
	req := out.last()
	if req.Kind != KindRequest {
		t.Fatalf("kind = %s, want request", req.Kind)
	}
	if len(req.Ranges) != 1 {
		t.Fatalf("ranges = %v", req.Ranges)
	}
	if req.Ranges[0].Origin != written.ID.Origin {
		t.Fatalf("range origin = %s", req.Ranges[0].Origin)
	}

	// Alice sends it.
	answer, err := aliceSync.Handle(ctx, req, &collector{})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(answer.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(answer.Records))
	}
	if string(answer.Records[0].Body) != "hello from alice" {
		t.Fatalf("body = %q", answer.Records[0].Body)
	}

	// Bob stores it.
	for _, rec := range answer.Records {
		if _, err := bob.Apply(ctx, rec, answer.Attachments, answer.AttachmentsFor(rec.ID)); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}

	// Now Bob has it.
	records, err := bob.Records(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("bob's records = %d, want 1", len(records))
	}
	if string(records[0].Body) != "hello from alice" {
		t.Fatalf("body = %q", records[0].Body)
	}
}

func TestSyncIsBidirectional(t *testing.T) {
	ctx := context.Background()
	alice, aliceStore, _ := newNode(t)
	bob, bobStore, _ := newNode(t)

	alice.Write(ctx, record.KindText, []byte("from alice"), nil, nil)
	bob.Write(ctx, record.KindText, []byte("from bob"), nil, nil)

	aliceSync := New(aliceStore)
	bobSync := New(bobStore)

	// Each side works out what the other is missing.
	aliceHello, _ := aliceSync.Hello(ctx)
	bobHello, _ := bobSync.Hello(ctx)

	bobOut := &collector{}
	if _, err := bobSync.Handle(ctx, aliceHello, bobOut); err != nil {
		t.Fatal(err)
	}
	aliceOut := &collector{}
	if _, err := aliceSync.Handle(ctx, bobHello, aliceOut); err != nil {
		t.Fatal(err)
	}

	// Both asked for one record.
	if len(bobOut.last().Ranges) != 1 {
		t.Errorf("bob asked for %v", bobOut.last().Ranges)
	}
	if len(aliceOut.last().Ranges) != 1 {
		t.Errorf("alice asked for %v", aliceOut.last().Ranges)
	}

	// And both answered.
	fromAlice, _ := aliceSync.Handle(ctx, bobOut.last(), &collector{})
	fromBob, _ := bobSync.Handle(ctx, aliceOut.last(), &collector{})

	for _, rec := range fromAlice.Records {
		_, _ = bob.Apply(ctx, rec, fromAlice.Attachments, fromAlice.AttachmentsFor(rec.ID))
	}
	for _, rec := range fromBob.Records {
		_, _ = alice.Apply(ctx, rec, fromBob.Attachments, fromBob.AttachmentsFor(rec.ID))
	}

	// Both now hold both records.
	aliceRecords, _ := alice.Records(ctx, 100)
	bobRecords, _ := bob.Records(ctx, 100)
	if len(aliceRecords) != 2 {
		t.Errorf("alice has %d records, want 2", len(aliceRecords))
	}
	if len(bobRecords) != 2 {
		t.Errorf("bob has %d records, want 2", len(bobRecords))
	}
}

func TestSyncStopsWhenNothingIsMissing(t *testing.T) {
	ctx := context.Background()
	_, aliceStore, _ := newNode(t)
	bob, bobStore, _ := newNode(t)

	aliceSync := New(aliceStore)
	bobSync := New(bobStore)

	hello, _ := aliceSync.Hello(ctx)
	out := &collector{}
	bobSync.Handle(ctx, hello, out)

	// Alice answers with her record.
	req := out.last()
	answer, _ := aliceSync.Handle(ctx, req, &collector{})
	for _, rec := range answer.Records {
		_, _ = bob.Apply(ctx, rec, answer.Attachments, answer.AttachmentsFor(rec.ID))
	}

	// A second exchange finds nothing missing.
	hello2, _ := aliceSync.Hello(ctx)
	out2 := &collector{}
	if _, err := bobSync.Handle(ctx, hello2, out2); err != nil {
		t.Fatal(err)
	}
	if len(out2.last().Ranges) != 0 {
		t.Errorf("bob asked for %v, want nothing", out2.last().Ranges)
	}
}

func TestTombstoneTravelsToTheOtherNode(t *testing.T) {
	ctx := context.Background()
	alice, aliceStore, _ := newNode(t)
	bob, bobStore, _ := newNode(t)

	// Alice writes a record and sends it to Bob.
	written, _ := alice.Write(ctx, record.KindText, []byte("secret"), nil, nil)
	aliceSync := New(aliceStore)
	bobSync := New(bobStore)

	hello, _ := aliceSync.Hello(ctx)
	out := &collector{}
	bobSync.Handle(ctx, hello, out)
	answer, _ := aliceSync.Handle(ctx, out.last(), &collector{})
	for _, rec := range answer.Records {
		_, _ = bob.Apply(ctx, rec, answer.Attachments, answer.AttachmentsFor(rec.ID))
	}

	// Now Alice deletes it.
	tomb, err := alice.WriteTombstone(ctx, record.Target{
		Origin: written.ID.Origin,
		From:   written.ID.Seq,
		To:     written.ID.Seq,
	})
	if err != nil {
		t.Fatal(err)
	}

	// The tombstone travels the same way.
	hello2, _ := aliceSync.Hello(ctx)
	out2 := &collector{}
	bobSync.Handle(ctx, hello2, out2)
	answer2, _ := aliceSync.Handle(ctx, out2.last(), &collector{})
	for _, rec := range answer2.Records {
		if _, err := bob.Apply(ctx, rec, answer2.Attachments, answer2.AttachmentsFor(rec.ID)); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}

	// Bob's copy of the content is gone.
	records, _ := bob.Records(ctx, 100)
	for _, r := range records {
		if r.ID == written.ID && len(r.Body) != 0 {
			t.Fatalf("the content survived on bob: %q", r.Body)
		}
	}
	// And the tombstone is in his log.
	found := false
	for _, r := range records {
		if r.ID == tomb.ID {
			found = true
		}
	}
	if !found {
		t.Error("the tombstone did not arrive")
	}
}
