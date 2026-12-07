package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"lanmsg/internal/record"
)

// StagingPath returns a path to write an attachment to, before it is
// attached to a record.
//
// The frontend hands over images and files as data URLs, so they have to be
// written to disk before they can be stored.
func (s *Store) StagingPath(name string) (string, error) {
	dir := filepath.Join(s.root, "staging")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("store: create staging dir: %w", err)
	}
	safe := filepath.Base(name)
	if safe == "" || safe == "." || safe == "/" {
		safe = "file"
	}
	return filepath.Join(dir, safe), nil
}

// WriteStaged writes bytes to a staging path.
func WriteStaged(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("store: write staged file: %w", err)
	}
	return nil
}

// PutAttachment stores bytes under their content hash and links them to a
// record.
//
// The same content stored twice takes one copy on disk. The link table
// holds the reference count, so a deletion only frees the bytes once no
// live record refers to them.
func (s *Store) PutAttachment(ctx context.Context, r record.Record, att record.Attachment, data []byte) error {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO attachments(hash, name, mime, size, path) VALUES(?, ?, ?, ?, ?)
ON CONFLICT(hash) DO NOTHING`,
		hash, att.Name, att.MIME, int64(len(data)), s.attachmentPath(hash)); err != nil {
		return fmt.Errorf("store: put attachment: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO record_attachments(record_origin, record_seq, hash, name, mime, size, position)
VALUES(?, ?, ?, ?, ?, ?, 0)
ON CONFLICT(record_origin, record_seq, hash) DO NOTHING`,
		r.ID.Origin, int64(r.ID.Seq), hash, att.Name, att.MIME, int64(len(data))); err != nil {
		return fmt.Errorf("store: link attachment: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}

	// Write the bytes outside the transaction, so a slow disk does not hold
	// the database lock.
	return s.writeAttachmentBytes(hash, data)
}

// Attachments returns the attachments of a record, in order.
func (s *Store) Attachments(ctx context.Context, id record.ID) ([]record.Attachment, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT hash, name, mime, size FROM record_attachments
WHERE record_origin = ? AND record_seq = ?
ORDER BY position ASC, hash ASC`, id.Origin, int64(id.Seq))
	if err != nil {
		return nil, fmt.Errorf("store: attachments: %w", err)
	}
	defer rows.Close()

	var out []record.Attachment
	for rows.Next() {
		var a record.Attachment
		if err := rows.Scan(&a.Hash, &a.Name, &a.MIME, &a.Size); err != nil {
			return nil, fmt.Errorf("store: scan attachment: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AttachmentBytes reads the content of an attachment.
func (s *Store) AttachmentBytes(ctx context.Context, hash string) ([]byte, error) {
	var path string
	err := s.db.QueryRowContext(ctx, `SELECT path FROM attachments WHERE hash = ?`, hash).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: attachment path: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("store: read attachment: %w", err)
	}
	return data, nil
}

// CountAttachments reports how many distinct attachments are stored.
//
// The same bytes sent twice are one attachment, however many records refer
// to it.
func (s *Store) CountAttachments(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM attachments`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count attachments: %w", err)
	}
	return n, nil
}

// releaseAttachment is the hook a deletion calls once a record's links are
// gone.
//
// The bytes stay on disk until nothing refers to them and the user collects
// the orphans. That way the capacity view can report what a deletion left
// behind, and the user decides when to give the space back.
func (s *Store) releaseAttachment(ctx context.Context, hash string) error {
	// The link row is removed by the caller. Nothing else to do here: the
	// attachment row stays so that the orphan can be reported and freed
	// later.
	return nil
}

// OrphanedAttachments returns the attachments that no live record refers to.
//
// They are the bytes left behind by a deletion, and can be freed with
// CollectOrphans.
func (s *Store) OrphanedAttachments(ctx context.Context) ([]record.Attachment, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT a.hash, a.name, a.mime, a.size FROM attachments a
LEFT JOIN record_attachments r ON r.hash = a.hash
WHERE r.hash IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("store: orphaned attachments: %w", err)
	}
	defer rows.Close()

	var out []record.Attachment
	for rows.Next() {
		var a record.Attachment
		if err := rows.Scan(&a.Hash, &a.Name, &a.MIME, &a.Size); err != nil {
			return nil, fmt.Errorf("store: scan orphan: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CollectOrphans frees the attachments that no record refers to.
//
// It returns how many were freed and how many bytes that was.
func (s *Store) CollectOrphans(ctx context.Context) (int, int64, error) {
	orphans, err := s.OrphanedAttachments(ctx)
	if err != nil {
		return 0, 0, err
	}
	var freed int64
	for _, a := range orphans {
		var path string
		err := s.db.QueryRowContext(ctx, `SELECT path FROM attachments WHERE hash = ?`, a.Hash).Scan(&path)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, 0, fmt.Errorf("store: orphan path: %w", err)
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM attachments WHERE hash = ?`, a.Hash); err != nil {
			return 0, 0, fmt.Errorf("store: delete orphan: %w", err)
		}
		if path != "" {
			os.Remove(path)
		}
		freed += a.Size
	}
	return len(orphans), freed, nil
}

// attachmentPath returns where an attachment's bytes live.
//
// The name is split into two levels so that one directory does not end up
// with a hundred thousand entries.
func (s *Store) attachmentPath(hash string) string {
	if len(hash) < 4 {
		return filepath.Join(s.AttachmentsDir(), hash)
	}
	return filepath.Join(s.AttachmentsDir(), hash[:2], hash[2:4], hash)
}

// writeAttachmentBytes writes the content to its path.
func (s *Store) writeAttachmentBytes(hash string, data []byte) error {
	path := s.attachmentPath(hash)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("store: create attachment dir: %w", err)
	}
	// Write to a temporary file and move it into place, so that a reader
	// never sees a half-written file.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".part-*")
	if err != nil {
		return fmt.Errorf("store: create temp file: %w", err)
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("store: write attachment: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("store: close attachment: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return fmt.Errorf("store: move attachment: %w", err)
	}
	return nil
}
