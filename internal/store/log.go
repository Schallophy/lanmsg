// Package store persists the shared log.
//
// The log is a set of records, each identified by (origin, seq). Nothing is
// ever edited in place: a deletion is a tombstone record that names the
// record it removes.
//
// Attachments are stored by the hash of their content, so that two records
// that carry the same image share one copy, and a deletion only removes the
// bytes once no live record refers to them.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"lanmsg/internal/record"
	"lanmsg/internal/vclock"

	// The pure Go SQLite driver. It is used so that the binary cross
	// compiles without cgo.
	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a record does not exist.
var ErrNotFound = errors.New("store: not found")

// Store owns the database and the attachment directory.
type Store struct {
	db   *sql.DB
	root string
}

// Open opens (or creates) the store rooted at the platform's data directory.
func Open() (*Store, error) {
	dir, err := DataDir()
	if err != nil {
		return nil, err
	}
	return OpenAt(dir)
}

// OpenAt opens (or creates) the store rooted at dir.
func OpenAt(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create data dir: %w", err)
	}
	dbPath := filepath.Join(dir, "lanmsg.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, fmt.Errorf("store: open db: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, root: dir}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// Root returns the store's data directory.
func (s *Store) Root() string { return s.root }

// AttachmentsDir returns the directory holding attachment bytes.
func (s *Store) AttachmentsDir() string { return filepath.Join(s.root, "attachments") }

// DataDir returns the per-user directory where lanmsg keeps its data.
//
// The LANMSG_DATA_DIR environment variable overrides the default location,
// which is useful for running more than one instance on the same machine.
func DataDir() (string, error) {
	if dir := os.Getenv("LANMSG_DATA_DIR"); dir != "" {
		return dir, nil
	}
	if runtime.GOOS == "windows" {
		if base := os.Getenv("APPDATA"); base != "" {
			return filepath.Join(base, "lanmsg"), nil
		}
	}
	if base := os.Getenv("XDG_DATA_HOME"); base != "" {
		return filepath.Join(base, "lanmsg"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("store: locate home: %w", err)
	}
	return filepath.Join(home, "Library", "Application Support", "lanmsg"), nil
}

func (s *Store) migrate(ctx context.Context) error {
	// A database from the point-to-point days has a different `attachments`
	// table. `CREATE TABLE IF NOT EXISTS` would leave it in place, and every
	// query against the new shape would fail. Detect it and move it aside.
	if err := s.migrateLegacy(ctx); err != nil {
		return err
	}

	schema := `
CREATE TABLE IF NOT EXISTS records (
    origin    TEXT    NOT NULL,
    seq       INTEGER NOT NULL,
    lamport   INTEGER NOT NULL,
    author    BLOB    NOT NULL DEFAULT x'',
    kind      TEXT    NOT NULL,
    body      BLOB    NOT NULL DEFAULT x'',
    reply_to  TEXT    NOT NULL DEFAULT '',
    at        INTEGER NOT NULL,
    signature BLOB    NOT NULL DEFAULT x'',
    deleted   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (origin, seq)
);
CREATE INDEX IF NOT EXISTS idx_records_order ON records(lamport, origin, seq);
CREATE INDEX IF NOT EXISTS idx_records_reply ON records(reply_to);

CREATE TABLE IF NOT EXISTS record_attachments (
    record_origin TEXT    NOT NULL,
    record_seq    INTEGER NOT NULL,
    hash          TEXT    NOT NULL,
    name          TEXT    NOT NULL,
    mime          TEXT    NOT NULL DEFAULT '',
    size          INTEGER NOT NULL DEFAULT 0,
    position      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (record_origin, record_seq, hash),
    FOREIGN KEY (record_origin, record_seq) REFERENCES records(origin, seq) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_recattach_hash ON record_attachments(hash);

CREATE TABLE IF NOT EXISTS attachments (
    hash  TEXT PRIMARY KEY,
    name  TEXT NOT NULL DEFAULT '',
    mime  TEXT NOT NULL DEFAULT '',
    size  INTEGER NOT NULL DEFAULT 0,
    path  TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS vector_clock (
    origin TEXT    NOT NULL PRIMARY KEY,
    seq    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS nodes (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL DEFAULT '',
    public_key BLOB NOT NULL DEFAULT '',
    fingerprint TEXT NOT NULL DEFAULT '',
    last_seen  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return nil
}

// migrateLegacy moves a point-to-point database out of the way.
//
// The old version kept private conversations in `messages` and `peers`.
// The shared log has no place for them: a message written to one peer has no
// origin or sequence number, and inventing them would put words in a node's
// mouth that it never wrote. So the old tables are renamed rather than
// dropped: the data is still there if someone wants it, and the new schema
// starts clean.
//
// Renaming instead of dropping is deliberate. A migration that silently
// deletes someone's message history is not a migration.
func (s *Store) migrateLegacy(ctx context.Context) error {
	var hasOld int
	err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM sqlite_master
WHERE type = 'table' AND name = 'messages'`).Scan(&hasOld)
	if err != nil {
		return fmt.Errorf("store: check legacy schema: %w", err)
	}
	if hasOld == 0 {
		return nil
	}

	// The old attachments table references messages, so it goes first.
	tables := []string{"attachments", "messages", "peers"}
	for _, t := range tables {
		var exists int
		err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, t).Scan(&exists)
		if err != nil {
			return fmt.Errorf("store: check legacy table %s: %w", t, err)
		}
		if exists == 0 {
			continue
		}
		legacy := t + "_legacy"
		if _, err := s.db.ExecContext(ctx,
			fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`, t, legacy)); err != nil {
			return fmt.Errorf("store: set aside legacy table %s: %w", t, err)
		}
	}
	return nil
}

// PutRecord stores a record if it is not already there.
//
// It reports whether the record was new. A record that is already known is
// left alone, so that putting a record twice is harmless.
func (s *Store) PutRecord(ctx context.Context, r record.Record) (bool, error) {
	replyTo := ""
	if r.ReplyTo != nil {
		replyTo = r.ReplyTo.String()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: begin: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
INSERT INTO records(origin, seq, lamport, author, kind, body, reply_to, at, signature)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(origin, seq) DO NOTHING`,
		r.ID.Origin, int64(r.ID.Seq), int64(r.Lamport), nonNil(r.Author), string(r.Kind),
		nonNil(r.Body), replyTo, r.At, nonNil(r.Signature))
	if err != nil {
		return false, fmt.Errorf("store: put record: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: put record: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO vector_clock(origin, seq) VALUES(?, ?)
ON CONFLICT(origin) DO UPDATE SET seq = MAX(seq, excluded.seq)`,
		r.ID.Origin, int64(r.ID.Seq)); err != nil {
		return false, fmt.Errorf("store: update clock: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: commit: %w", err)
	}
	return true, nil
}

// HasRecord reports whether a record is already stored.
func (s *Store) HasRecord(ctx context.Context, id record.ID) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM records WHERE origin = ? AND seq = ?`, id.Origin, int64(id.Seq)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: has record: %w", err)
	}
	return true, nil
}

// Records returns every record, in the log's global order.
//
// Deleted records are included: their content is gone, but the tombstone
// that removed them is part of the log.
func (s *Store) Records(ctx context.Context, limit int) ([]record.Record, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT origin, seq, lamport, author, kind, body, reply_to, at, signature, deleted
FROM records ORDER BY lamport ASC, origin ASC, seq ASC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: records: %w", err)
	}
	defer rows.Close()

	var out []record.Record
	for rows.Next() {
		var r record.Record
		var origin string
		var seq, lamport, at int64
		var kind, replyTo string
		var deleted int
		if err := rows.Scan(&origin, &seq, &lamport, &r.Author, &kind, &r.Body,
			&replyTo, &at, &r.Signature, &deleted); err != nil {
			return nil, fmt.Errorf("store: scan record: %w", err)
		}
		r.Deleted = deleted != 0
		r.ID = record.ID{Origin: origin, Seq: uint64(seq)}
		r.Lamport = uint64(lamport)
		r.Kind = record.Kind(kind)
		r.At = at
		if replyTo != "" {
			if id, ok := parseIDString(replyTo); ok {
				r.ReplyTo = &id
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecordsFrom returns the records a node wrote, from a sequence number on.
//
// It is used to answer a sync request for a range.
func (s *Store) RecordsFrom(ctx context.Context, origin string, from, to uint64) ([]record.Record, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT origin, seq, lamport, author, kind, body, reply_to, at, signature, deleted
FROM records WHERE origin = ? AND seq >= ? AND seq <= ?
ORDER BY seq ASC`, origin, int64(from), int64(to))
	if err != nil {
		return nil, fmt.Errorf("store: records from: %w", err)
	}
	defer rows.Close()

	var out []record.Record
	for rows.Next() {
		var r record.Record
		var seq, lamport, at int64
		var kind, replyTo string
		var deleted int
		if err := rows.Scan(&r.ID.Origin, &seq, &lamport, &r.Author, &kind, &r.Body,
			&replyTo, &at, &r.Signature, &deleted); err != nil {
			return nil, fmt.Errorf("store: scan record: %w", err)
		}
		r.Deleted = deleted != 0
		r.ID.Seq = uint64(seq)
		r.Lamport = uint64(lamport)
		r.Kind = record.Kind(kind)
		r.At = at
		if replyTo != "" {
			if id, ok := parseIDString(replyTo); ok {
				r.ReplyTo = &id
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRecord removes a record's content but keeps its row, so that the
// log still shows that something was there.
//
// The record's attachments are freed as well: an attachment that no other
// record still refers to loses its bytes here, so that a deletion gives the
// disk space back rather than leaving it to a later cleanup.
func (s *Store) DeleteRecord(ctx context.Context, id record.ID) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer tx.Rollback()

	// Which attachments does this record hold?
	rows, err := tx.QueryContext(ctx,
		`SELECT hash FROM record_attachments WHERE record_origin = ? AND record_seq = ?`,
		id.Origin, int64(id.Seq))
	if err != nil {
		return fmt.Errorf("store: read attachments: %w", err)
	}
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return fmt.Errorf("store: scan attachment: %w", err)
		}
		hashes = append(hashes, h)
	}
	rows.Close()

	if _, err := tx.ExecContext(ctx,
		`UPDATE records SET deleted = 1, body = x'' WHERE origin = ? AND seq = ?`,
		id.Origin, int64(id.Seq)); err != nil {
		return fmt.Errorf("store: delete record: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM record_attachments WHERE record_origin = ? AND record_seq = ?`,
		id.Origin, int64(id.Seq)); err != nil {
		return fmt.Errorf("store: release attachments: %w", err)
	}

	// Free the bytes of any attachment that is now unreferenced.
	var dropPaths []string
	for _, h := range hashes {
		var refs int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM record_attachments WHERE hash = ?`, h).Scan(&refs); err != nil {
			return fmt.Errorf("store: count references: %w", err)
		}
		if refs > 0 {
			// Another record still holds these bytes.
			continue
		}
		var path string
		if err := tx.QueryRowContext(ctx,
			`SELECT path FROM attachments WHERE hash = ?`, h).Scan(&path); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: attachment path: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM attachments WHERE hash = ?`, h); err != nil {
			return fmt.Errorf("store: drop attachment: %w", err)
		}
		if path != "" {
			dropPaths = append(dropPaths, path)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}

	// The rows are gone; now the files. Removing them before the commit
	// would lose the bytes if the commit failed, so a stray file is the
	// safer of the two failures.
	for _, path := range dropPaths {
		os.Remove(path)
	}
	return nil
}

// IsDeleted reports whether a record's content was removed.
func (s *Store) IsDeleted(ctx context.Context, id record.ID) (bool, error) {
	var deleted int
	err := s.db.QueryRowContext(ctx,
		`SELECT deleted FROM records WHERE origin = ? AND seq = ?`, id.Origin, int64(id.Seq)).Scan(&deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("store: is deleted: %w", err)
	}
	return deleted != 0, nil
}

// Clock returns this node's vector clock.
func (s *Store) Clock(ctx context.Context) (vclock.Clock, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT origin, seq FROM vector_clock`)
	if err != nil {
		return nil, fmt.Errorf("store: clock: %w", err)
	}
	defer rows.Close()

	c := vclock.New()
	for rows.Next() {
		var origin string
		var seq int64
		if err := rows.Scan(&origin, &seq); err != nil {
			return nil, fmt.Errorf("store: scan clock: %w", err)
		}
		c.Set(origin, uint64(seq))
	}
	return c, rows.Err()
}

// SetClock replaces the vector clock.
func (s *Store) SetClock(ctx context.Context, c vclock.Clock) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM vector_clock`); err != nil {
		return fmt.Errorf("store: clear clock: %w", err)
	}
	for origin, seq := range c {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO vector_clock(origin, seq) VALUES(?, ?)`, origin, int64(seq)); err != nil {
			return fmt.Errorf("store: set clock: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// NextSeq returns the next sequence number for a node.
//
// It is the highest sequence number held from that node, plus one.
func (s *Store) NextSeq(ctx context.Context, origin string) (uint64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx,
		`SELECT seq FROM vector_clock WHERE origin = ?`, origin).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: next seq: %w", err)
	}
	return uint64(seq) + 1, nil
}

// nonNil returns an empty slice for a nil input.
//
// A nil slice is stored as NULL, which would break the NOT NULL columns.
func nonNil(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

// parseIDString reads an id written by record.ID.String.
func parseIDString(s string) (record.ID, bool) {
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return record.ID{}, false
	}
	var seq uint64
	if _, err := fmt.Sscanf(s[i+1:], "%d", &seq); err != nil {
		return record.ID{}, false
	}
	return record.ID{Origin: s[:i], Seq: seq}, true
}

// sortRecords keeps the records in the log's order.
func sortRecords(records []record.Record) {
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.Lamport != b.Lamport {
			return a.Lamport < b.Lamport
		}
		return a.ID.Less(b.ID)
	})
}

// nowMillis returns the current time in milliseconds.
func nowMillis() int64 { return time.Now().UnixMilli() }

// CountRecords reports how many records the log holds.
func (s *Store) CountRecords(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM records`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count records: %w", err)
	}
	return n, nil
}
