package app

import (
	"os"
	"path/filepath"
	"testing"

	"lanmsg/internal/secret"
)

// TestAnAttachmentKnowsWhereItLives checks that a record's attachment comes
// with the path on disk.
//
// The webview fetches an image through /attachment/<id>, and clicking a file
// opens it in the file manager. Both need the path; without it an image
// arrives as a broken frame and a file click does nothing.
func TestAnAttachmentKnowsWhereItLives(t *testing.T) {
	sec, _ := secret.New()
	a, _ := newNodeWithSecret(t, sec)

	dir := t.TempDir()
	imagePath := filepath.Join(dir, "shot.png")
	png := []byte("\x89PNG\r\n\x1a\n a picture")
	if err := os.WriteFile(imagePath, png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.SendImage(imagePath); err != nil {
		t.Fatal(err)
	}

	views, err := a.Records(10)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, v := range views {
		for _, f := range v.Files {
			found = true
			if f.Path == "" {
				t.Error("the attachment has no path on disk")
			}
			if f.ImageURL == "" {
				t.Error("the image has no URL")
			}
			if _, err := os.Stat(f.Path); err != nil {
				t.Errorf("the path does not exist: %v", err)
			}
		}
	}
	if !found {
		t.Fatal("the record has no attachment")
	}
}
