package log

import (
	"context"
	"testing"

	"lanmsg/internal/record"
)

// TestRecordsWrittenBeforeAKeyChangeStillRead checks that adopting another
// node's key does not make this node's own history unreadable.
//
// A node that joins an existing log gives up its key for the log's. Its
// earlier records were written with the key it had then; without keeping it,
// every message it wrote yesterday becomes ciphertext.
func TestRecordsWrittenBeforeAKeyChangeStillRead(t *testing.T) {
	ctx := context.Background()
	oldKey := []byte("the key this node started with, 32b")
	newKey := []byte("the key of the log it joined, 32byt")

	// Write with the old key.
	before, _, _ := newLog(t, oldKey)
	rec, err := before.Write(ctx, record.KindText, []byte("写在这台机器加入之前"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Now the node has adopted the new key, keeping the old one to read.
	after, _, _ := newLogWithOld(t, newKey, [][]byte{oldKey})

	// The old record still reads.
	if got := string(after.Decrypt(rec.Body)); got != "写在这台机器加入之前" {
		t.Fatalf("old record reads as %q", got)
	}

	// And a new record uses the current key.
	fresh, err := after.Write(ctx, record.KindText, []byte("加入之后"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(after.Decrypt(fresh.Body)); got != "加入之后" {
		t.Fatalf("new record reads as %q", got)
	}
}

// TestAnUnknownKeyLeavesTheBodyAlone checks what a record from a node with a
// different key looks like: it stays ciphertext rather than becoming empty.
func TestAnUnknownKeyLeavesTheBodyAlone(t *testing.T) {
	ctx := context.Background()
	writer, _, _ := newLog(t, []byte("some other node's key, 32 bytes!!"))
	rec, err := writer.Write(ctx, record.KindText, []byte("not for us"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	reader, _, _ := newLog(t, []byte("this node's own key, 32 bytes!!!"))
	got := reader.Decrypt(rec.Body)
	if string(got) == "not for us" {
		t.Fatal("decrypted with a key it does not have")
	}
	if len(got) == 0 {
		t.Fatal("the body was blanked instead of left as ciphertext")
	}
}
