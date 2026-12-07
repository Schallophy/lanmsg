package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"lanmsg/internal/record"
	"lanmsg/internal/secret"
)

// clipboardSpy records what was put on the clipboard.
type clipboardSpy struct {
	mu     sync.Mutex
	texts  []string
	images []string
}

func (c *clipboardSpy) text(_ context.Context, s string) error {
	c.mu.Lock()
	c.texts = append(c.texts, s)
	c.mu.Unlock()
	return nil
}

func (c *clipboardSpy) image(_ context.Context, path string) error {
	c.mu.Lock()
	c.images = append(c.images, path)
	c.mu.Unlock()
	return nil
}

func (c *clipboardSpy) got() (texts, images []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...), append([]string(nil), c.images...)
}

// spy installs the clipboard spy on a node.
func spy(a *App) *clipboardSpy {
	s := &clipboardSpy{}
	a.copyText = s.text
	a.copyImage = s.image
	return s
}

// waitForCopy waits for the clipboard write, which runs off the receive loop.
func waitForCopy(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the clipboard was never written")
}

// TestAutoCopyCopiesARecordFromAnotherNode checks the "收到即复制" switch.
//
// It used to be stored and shown but never read, so turning it on changed
// nothing.
func TestAutoCopyCopiesARecordFromAnotherNode(t *testing.T) {
	sec, err := secret.New()
	if err != nil {
		t.Fatal(err)
	}
	alice, _ := newNodeWithSecret(t, sec)
	bob, _ := newNodeWithSecret(t, sec)
	if err := bob.SetAutoCopyEnabled(true); err != nil {
		t.Fatal(err)
	}
	s := spy(bob)

	rec, err := alice.log.Write(context.Background(), record.KindText, []byte("报错：TypeError"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.log.Apply(context.Background(), rec, nil, nil); err != nil {
		t.Fatal(err)
	}
	bob.emitRecord(rec)

	waitForCopy(t, func() bool {
		texts, _ := s.got()
		return len(texts) == 1 && texts[0] == "报错：TypeError"
	})
}

// TestAutoCopyIsOffByDefault checks that nothing is copied unless asked.
func TestAutoCopyIsOffByDefault(t *testing.T) {
	sec, _ := secret.New()
	alice, _ := newNodeWithSecret(t, sec)
	bob, _ := newNodeWithSecret(t, sec)
	s := spy(bob)

	rec, err := alice.log.Write(context.Background(), record.KindText, []byte("hello"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.log.Apply(context.Background(), rec, nil, nil); err != nil {
		t.Fatal(err)
	}
	bob.emitRecord(rec)

	// Give the copy a chance to happen, then check it did not.
	time.Sleep(100 * time.Millisecond)
	texts, images := s.got()
	if len(texts) != 0 || len(images) != 0 {
		t.Fatalf("copied without being asked: %v %v", texts, images)
	}
}

// TestAutoCopyIgnoresThisNodesOwnRecords checks that writing on this machine
// does not overwrite what the user has on the clipboard.
func TestAutoCopyIgnoresThisNodesOwnRecords(t *testing.T) {
	sec, _ := secret.New()
	a, _ := newNodeWithSecret(t, sec)
	if err := a.SetAutoCopyEnabled(true); err != nil {
		t.Fatal(err)
	}
	s := spy(a)

	if err := a.SendText("mine", nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	texts, _ := s.got()
	if len(texts) != 0 {
		t.Fatalf("copied this node's own record: %v", texts)
	}
}
