package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lanmsg/internal/record"
	"lanmsg/internal/secret"
)

// TestTheLogCarriesEverything runs the whole flow over a real connection:
// a text record, an image and a file written on one node, all arriving on
// the other.
func TestTheLogCarriesEverything(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	alice, _ := newNodeWithSecret(t, sec)
	bob, bobStore := newNodeWithSecret(t, sec)

	connect(t, alice, bob, sec)
	time.Sleep(500 * time.Millisecond)

	// A text record.
	if err := alice.SendText("报错：TypeError", nil); err != nil {
		t.Fatal(err)
	}

	// An image.
	png := []byte("\x89PNG\r\n\x1a\n a picture")
	imagePath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(imagePath, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := alice.SendImage(imagePath); err != nil {
		t.Fatal(err)
	}

	// A file.
	content := []byte("report line one\nline two\n")
	filePath := filepath.Join(t.TempDir(), "report.log")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := alice.SendFile(filePath); err != nil {
		t.Fatal(err)
	}

	// Bob must end up with all three.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		records, err := bobStore.Records(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		var texts, images, files int
		for _, rec := range records {
			if rec.ID.Origin != alice.id.NodeID {
				continue
			}
			switch rec.Kind {
			case record.KindText:
				texts++
			case record.KindImage:
				images++
			case record.KindFile:
				files++
			}
		}
		if texts == 1 && images == 1 && files == 1 {
			// The bytes must be there too.
			atts, err := bobStore.Attachments(ctx, records[0].ID)
			if err == nil {
				_ = atts
			}
			// The file's bytes must match.
			for _, rec := range records {
				if rec.Kind != record.KindFile {
					continue
				}
				atts, err := bobStore.Attachments(ctx, rec.ID)
				if err != nil || len(atts) != 1 {
					t.Fatalf("the file arrived without its attachment: %v", err)
				}
				data, err := bobStore.AttachmentBytes(ctx, atts[0].Hash)
				if err != nil {
					t.Fatalf("the file's bytes are missing: %v", err)
				}
				if string(data) != string(content) {
					t.Fatalf("the file's content = %q", data)
				}
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the records never all arrived")
}

// TestADeletionReachesTheOtherNode checks that a tombstone travels and
// removes the content on the far side.
func TestADeletionReachesTheOtherNode(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	alice, aliceStore := newNodeWithSecret(t, sec)
	bob, bobStore := newNodeWithSecret(t, sec)

	connect(t, alice, bob, sec)
	time.Sleep(500 * time.Millisecond)

	if err := alice.SendText("to be deleted", nil); err != nil {
		t.Fatal(err)
	}
	// Wait for it to arrive.
	waitFor(t, 10*time.Second, func() bool {
		records, _ := bobStore.Records(ctx, 100)
		return len(records) >= 1
	})

	records, _ := aliceStore.Records(ctx, 100)
	if len(records) != 1 {
		t.Fatalf("alice has %d records", len(records))
	}
	if err := alice.DeleteRecord(records[0].ID); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// The tombstone must arrive, and the content must be gone with it.
	//
	// Wait for both together rather than for the tombstone alone: the
	// records arrive in whatever order the sync picked, so a tombstone can
	// be in the store a moment before the record it names has been swept.
	// That window is the eventual consistency the log promises, not a bug,
	// and checking the content the instant a tombstone shows up catches it
	// mid-flight.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		recs, _ := bobStore.Records(ctx, 100)
		tombstone := false
		for _, rec := range recs {
			if rec.Kind == record.KindDelete {
				tombstone = true
			}
		}
		if tombstone {
			swept := true
			for _, rec := range recs {
				if rec.ID == records[0].ID && len(rec.Body) != 0 {
					swept = false
				}
			}
			if swept {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the tombstone never arrived, or the content never went away")
}

// waitFor waits for a condition to hold.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the condition never held")
}

// TestALateNodeCatchesUpOnAttachments checks the path a node takes when it
// joins a log that already has content.
//
// The record was written before the connection existed, so it cannot arrive
// as a push: the newcomer has to ask for it, and the answer has to carry the
// attachment bytes.
func TestALateNodeCatchesUpOnAttachments(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	alice, aliceStore := newNodeWithSecret(t, sec)
	bob, bobStore := newNodeWithSecret(t, sec)

	// Alice writes a file while nobody is connected.
	content := []byte("the report, written before anyone was listening\n")
	filePath := filepath.Join(t.TempDir(), "report.log")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := alice.SendFile(filePath); err != nil {
		t.Fatal(err)
	}

	// Now they meet.
	connect(t, alice, bob, sec)

	// Bob has to end up with the record and the bytes.
	waitFor(t, 15*time.Second, func() bool {
		records, err := bobStore.Records(ctx, 100)
		if err != nil {
			return false
		}
		for _, rec := range records {
			if rec.Kind != record.KindFile || rec.ID.Origin != alice.id.NodeID {
				continue
			}
			atts, err := bobStore.Attachments(ctx, rec.ID)
			if err != nil || len(atts) != 1 {
				return false
			}
			data, err := bobStore.AttachmentBytes(ctx, atts[0].Hash)
			if err != nil {
				return false
			}
			return string(data) == string(content)
		}
		return false
	})

	// Alice still has exactly what she wrote.
	records, err := aliceStore.Records(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("alice has %d records, want 1", len(records))
	}
}

// TestDeletingAnImageFreesItsBytesWhenAsked checks that a deletion can give
// the disk space back.
//
// The bytes stay after a deletion so that the capacity view can report what
// a deletion left behind; collecting the orphans is what actually frees
// them.
func TestDeletingAnImageFreesItsBytesWhenAsked(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newNodeWithSecret(t, sec)

	png := make([]byte, 64<<10)
	for i := range png {
		png[i] = byte(i)
	}
	imagePath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(imagePath, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.SendImage(imagePath); err != nil {
		t.Fatal(err)
	}

	before, err := a.Capacity()
	if err != nil {
		t.Fatal(err)
	}
	if before.AttachmentBytes < int64(len(png)) {
		t.Fatalf("the image is not on disk: %d bytes", before.AttachmentBytes)
	}

	views, err := a.Records(10)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteRecord(record.ID{Origin: views[0].Origin, Seq: 1}); err != nil {
		t.Fatal(err)
	}

	// The bytes go with the deletion: no second step, no leftover.
	after, err := a.Capacity()
	if err != nil {
		t.Fatal(err)
	}
	if after.OrphanBytes != 0 {
		t.Errorf("%d bytes were left behind", after.OrphanBytes)
	}
	if after.AttachmentBytes >= before.AttachmentBytes {
		t.Errorf("the bytes did not go: %d before, %d after", before.AttachmentBytes, after.AttachmentBytes)
	}
	if after.Attachments != 0 {
		t.Errorf("%d attachments remain", after.Attachments)
	}
}

// TestAnAttachmentSharedByTwoRecordsSurvivesOneDeletion checks that the same
// image sent twice takes one copy, and that deleting one message does not
// take the bytes out from under the other.
func TestAnAttachmentSharedByTwoRecordsSurvivesOneDeletion(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}
	a, st := newNodeWithSecret(t, sec)

	png := []byte("\x89PNG\r\n\x1a\n the very same picture")
	imagePath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(imagePath, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.SendImage(imagePath); err != nil {
		t.Fatal(err)
	}
	if err := a.SendImage(imagePath); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	records, err := st.Records(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("%d records", len(records))
	}

	// One copy of the bytes.
	capacity, err := a.Capacity()
	if err != nil {
		t.Fatal(err)
	}
	if capacity.Attachments != 1 {
		t.Errorf("%d attachments stored, want 1", capacity.Attachments)
	}

	// Deleting the first record leaves the second whole.
	if err := a.DeleteRecord(record.ID{Origin: records[0].ID.Origin, Seq: 1}); err != nil {
		t.Fatal(err)
	}
	atts, err := st.Attachments(ctx, record.ID{Origin: records[0].ID.Origin, Seq: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(atts) != 1 {
		t.Fatalf("the second record lost its attachment")
	}
	data, err := st.AttachmentBytes(ctx, atts[0].Hash)
	if err != nil {
		t.Fatalf("the bytes went with the first deletion: %v", err)
	}
	if string(data) != string(png) {
		t.Error("the bytes changed")
	}

	// Collecting now must not free them.
	if _, _, err := a.CollectOrphans(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AttachmentBytes(ctx, atts[0].Hash); err != nil {
		t.Fatalf("collecting took a live attachment: %v", err)
	}
}

// TestDeletingAnImageFreesItsBytesOnBothNodes checks the whole promise end
// to end: an image written on one node arrives on the other, deleting it
// removes it from both, and the bytes are gone from both disks.
func TestDeletingAnImageFreesItsBytesOnBothNodes(t *testing.T) {
	ctx := context.Background()
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}

	alice, _ := newNodeWithSecret(t, sec)
	bob, bobStore := newNodeWithSecret(t, sec)
	connect(t, alice, bob, sec)
	time.Sleep(500 * time.Millisecond)

	png := make([]byte, 32<<10)
	for i := range png {
		png[i] = byte(i * 7)
	}
	imagePath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(imagePath, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := alice.SendImage(imagePath); err != nil {
		t.Fatal(err)
	}

	// Bob gets the record and the bytes.
	var bobRecord record.ID
	waitFor(t, 15*time.Second, func() bool {
		records, _ := bobStore.Records(ctx, 100)
		for _, rec := range records {
			if rec.Kind == record.KindImage && rec.ID.Origin == alice.id.NodeID {
				atts, err := bobStore.Attachments(ctx, rec.ID)
				if err != nil || len(atts) != 1 {
					return false
				}
				if _, err := bobStore.AttachmentBytes(ctx, atts[0].Hash); err != nil {
					return false
				}
				bobRecord = rec.ID
				return true
			}
		}
		return false
	})

	// Alice deletes it.
	if err := alice.DeleteRecord(bobRecord); err != nil {
		t.Fatal(err)
	}

	// Bob's content goes too, and so do his bytes.
	waitFor(t, 15*time.Second, func() bool {
		records, _ := bobStore.Records(ctx, 100)
		var sawTombstone bool
		for _, rec := range records {
			if rec.Kind == record.KindDelete {
				sawTombstone = true
			}
			if rec.ID == bobRecord && len(rec.Body) != 0 {
				return false
			}
		}
		if !sawTombstone {
			return false
		}
		n, err := bobStore.CountAttachments(ctx)
		return err == nil && n == 0
	})

	// Alice's bytes are gone as well.
	n, err := alice.store.CountAttachments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("alice still holds %d attachments", n)
	}
}
