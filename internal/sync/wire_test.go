package sync

import (
	"bytes"
	"testing"

	"lanmsg/internal/record"
	"lanmsg/internal/vclock"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	clock := vclock.New()
	clock.Set("node-a", 10)
	clock.Set("node-b", 3)

	msg := Message{
		Kind:  KindRecords,
		Clock: clock,
		Ranges: []vclock.Range{
			{Origin: "node-c", From: 1, To: 5},
		},
		Records: []record.Record{
			{
				ID:        record.ID{Origin: "node-a", Seq: 7},
				Lamport:   42,
				Author:    []byte{1, 2, 3},
				Kind:      record.KindText,
				Body:      []byte("hello"),
				At:        1234,
				Signature: []byte{9, 9},
				ReplyTo:   &record.ID{Origin: "node-b", Seq: 2},
			},
		},
		Attachments: map[string][]byte{
			"hash1": {1, 2, 3, 4},
		},
	}

	data, err := Encode(msg)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	got, err := Decode(data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Kind != KindRecords {
		t.Errorf("kind = %s", got.Kind)
	}
	if got.Clock.Get("node-a") != 10 || got.Clock.Get("node-b") != 3 {
		t.Errorf("clock = %v", got.Clock)
	}
	if len(got.Ranges) != 1 || got.Ranges[0].Origin != "node-c" || got.Ranges[0].To != 5 {
		t.Errorf("ranges = %v", got.Ranges)
	}
	if len(got.Records) != 1 {
		t.Fatalf("records = %d", len(got.Records))
	}
	rec := got.Records[0]
	if rec.ID.Origin != "node-a" || rec.ID.Seq != 7 {
		t.Errorf("id = %v", rec.ID)
	}
	if rec.Lamport != 42 {
		t.Errorf("lamport = %d", rec.Lamport)
	}
	if !bytes.Equal(rec.Author, []byte{1, 2, 3}) {
		t.Errorf("author = %v", rec.Author)
	}
	if !bytes.Equal(rec.Body, []byte("hello")) {
		t.Errorf("body = %q", rec.Body)
	}
	if !bytes.Equal(rec.Signature, []byte{9, 9}) {
		t.Errorf("signature = %v", rec.Signature)
	}
	if rec.ReplyTo == nil || rec.ReplyTo.Origin != "node-b" || rec.ReplyTo.Seq != 2 {
		t.Errorf("replyTo = %v", rec.ReplyTo)
	}
	if !bytes.Equal(got.Attachments["hash1"], []byte{1, 2, 3, 4}) {
		t.Errorf("attachment = %v", got.Attachments["hash1"])
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	if _, err := Decode([]byte("not json")); err == nil {
		t.Error("garbage was accepted")
	}
}

func TestDecodeRejectsBadBase64(t *testing.T) {
	bad := []byte(`{"kind":"records","records":[{"origin":"a","seq":1,"body":"!!!"}]}`)
	if _, err := Decode(bad); err == nil {
		t.Error("a bad body was accepted")
	}
}

func TestEmptyMessageRoundTrip(t *testing.T) {
	msg := Message{Kind: KindHello, Clock: vclock.New()}
	data, err := Encode(msg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != KindHello {
		t.Errorf("kind = %s", got.Kind)
	}
	if len(got.Records) != 0 || len(got.Attachments) != 0 {
		t.Errorf("the message is not empty: %+v", got)
	}
}
