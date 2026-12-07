package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"lanmsg/internal/record"
)

// TestAnOldDatabaseOpensAndKeepsItsData checks the migration from the
// point-to-point days.
//
// The old schema had `messages`, `peers` and an `attachments` table keyed by
// message id. The new one keys attachments by content hash. Left alone,
// `CREATE TABLE IF NOT EXISTS` would keep the old table and every query
// against the new shape would fail, so the old tables are renamed.
func TestAnOldDatabaseOpensAndKeepsItsData(t *testing.T) {
	dir := t.TempDir()

	// Write the old schema by hand.
	db, err := sql.Open("sqlite", filepath.Join(dir, "lanmsg.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE peers (id TEXT PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE messages (
    id TEXT PRIMARY KEY, peer_id TEXT NOT NULL, direction TEXT NOT NULL,
    kind TEXT NOT NULL, body TEXT NOT NULL DEFAULT '',
    sent_at INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE attachments (
    id TEXT PRIMARY KEY, message_id TEXT NOT NULL,
    name TEXT NOT NULL, mime TEXT NOT NULL DEFAULT '',
    size INTEGER NOT NULL DEFAULT 0, path TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL);
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT INTO messages VALUES('m1','peer1','in','text','old words',1000,1000);
INSERT INTO settings VALUES('node.id','oldnode');
`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// The new store opens it.
	st, err := OpenAt(dir)
	if err != nil {
		t.Fatalf("open the old database: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// The new tables work.
	if _, err := st.Records(ctx, 10); err != nil {
		t.Fatalf("the log does not work after migration: %v", err)
	}
	r := makeRecord("n", 1, 1, "")
	if _, err := st.PutRecord(ctx, r); err != nil {
		t.Fatal(err)
	}
	att := record.Attachment{Name: "a.txt", MIME: "text/plain", Size: 5}
	if err := st.PutAttachment(ctx, r, att, []byte("hello")); err != nil {
		t.Fatalf("attachments do not work after migration: %v", err)
	}

	// The old words are still there, under a name that says they are old.
	var body string
	if err := st.db.QueryRow(`SELECT body FROM messages_legacy WHERE id = 'm1'`).Scan(&body); err != nil {
		t.Fatalf("the old message is gone: %v", err)
	}
	if body != "old words" {
		t.Errorf("the old message changed: %q", body)
	}
}
