package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Direction describes whether a message was received or sent.
type Direction string

// Message directions.
const (
	DirectionIn  Direction = "in"
	DirectionOut Direction = "out"
)

// Kind describes what a message carries.
type Kind string

// Message kinds.
const (
	KindText Kind = "text"
	KindFile Kind = "file"
)

// Peer is a node known to this one.
type Peer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Platform    string `json:"platform"`
	Fingerprint string `json:"fingerprint"`
	Approved    bool   `json:"approved"`
	LastSeen    int64  `json:"lastSeen"`
}

// Message is one entry in a conversation.
type Message struct {
	ID        string       `json:"id"`
	PeerID    string       `json:"peerId"`
	Direction Direction    `json:"direction"`
	Kind      Kind         `json:"kind"`
	Body      string       `json:"body"`
	SentAt    int64        `json:"sentAt"`
	CreatedAt int64        `json:"createdAt"`
	Files     []Attachment `json:"files"`
}

// Attachment is a file that belongs to a message.
type Attachment struct {
	ID        string `json:"id"`
	MessageID string `json:"messageId"`
	Name      string `json:"name"`
	MIME      string `json:"mime"`
	Size      int64  `json:"size"`
	Path      string `json:"path"`
	CreatedAt int64  `json:"createdAt"`
}

// UpsertPeer records or refreshes a peer.
func (s *Store) UpsertPeer(ctx context.Context, p Peer) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO peers(id, name, platform, fingerprint, approved, last_seen)
VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    name = excluded.name,
    platform = excluded.platform,
    fingerprint = excluded.fingerprint,
    last_seen = excluded.last_seen`,
		p.ID, p.Name, p.Platform, p.Fingerprint, boolInt(p.Approved), p.LastSeen)
	if err != nil {
		return fmt.Errorf("store: upsert peer: %w", err)
	}
	return nil
}

// ListPeers returns every known peer, most recently seen first.
func (s *Store) ListPeers(ctx context.Context) ([]Peer, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, platform, fingerprint, approved, last_seen FROM peers ORDER BY last_seen DESC`)
	if err != nil {
		return nil, fmt.Errorf("store: list peers: %w", err)
	}
	defer rows.Close()

	var out []Peer
	for rows.Next() {
		var p Peer
		var approved int
		if err := rows.Scan(&p.ID, &p.Name, &p.Platform, &p.Fingerprint, &approved, &p.LastSeen); err != nil {
			return nil, fmt.Errorf("store: scan peer: %w", err)
		}
		p.Approved = approved != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

// PeerApproved reports whether the user has approved this peer.
func (s *Store) PeerApproved(ctx context.Context, id string) (bool, error) {
	var approved int
	err := s.db.QueryRowContext(ctx, `SELECT approved FROM peers WHERE id = ?`, id).Scan(&approved)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: peer approved: %w", err)
	}
	return approved != 0, nil
}

// SetPeerApproved records the user's decision about a peer.
func (s *Store) SetPeerApproved(ctx context.Context, id string, approved bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE peers SET approved = ? WHERE id = ?`, boolInt(approved), id)
	if err != nil {
		return fmt.Errorf("store: set peer approved: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// The peer may not be known yet; create a placeholder row.
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO peers(id, name, approved) VALUES(?, '', ?) ON CONFLICT(id) DO UPDATE SET approved = excluded.approved`,
			id, boolInt(approved))
		if err != nil {
			return fmt.Errorf("store: set peer approved: %w", err)
		}
	}
	return nil
}

// SaveMessage stores a message and its attachments.
func (s *Store) SaveMessage(ctx context.Context, m Message) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO messages(id, peer_id, direction, kind, body, sent_at, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET body = excluded.body`,
		m.ID, m.PeerID, string(m.Direction), string(m.Kind), m.Body, m.SentAt, m.CreatedAt); err != nil {
		return fmt.Errorf("store: save message: %w", err)
	}
	for i := range m.Files {
		f := m.Files[i]
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO attachments(id, message_id, name, mime, size, path, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO UPDATE SET path = excluded.path, size = excluded.size`,
			f.ID, m.ID, f.Name, f.MIME, f.Size, f.Path, f.CreatedAt); err != nil {
			return fmt.Errorf("store: save attachment: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// ListMessages returns the conversation with a peer, oldest first.
func (s *Store) ListMessages(ctx context.Context, peerID string, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, peer_id, direction, kind, body, sent_at, created_at
		 FROM messages WHERE peer_id = ? ORDER BY created_at DESC LIMIT ?`, peerID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}
	defer rows.Close()

	var rev []Message
	for rows.Next() {
		var m Message
		var dir, kind string
		if err := rows.Scan(&m.ID, &m.PeerID, &dir, &kind, &m.Body, &m.SentAt, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: scan message: %w", err)
		}
		m.Direction = Direction(dir)
		m.Kind = Kind(kind)
		rev = append(rev, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Reverse into chronological order.
	out := make([]Message, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	if err := s.attachFiles(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) attachFiles(ctx context.Context, msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	for i := range msgs {
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, message_id, name, mime, size, path, created_at
			 FROM attachments WHERE message_id = ? ORDER BY created_at`, msgs[i].ID)
		if err != nil {
			return fmt.Errorf("store: list attachments: %w", err)
		}
		var files []Attachment
		for rows.Next() {
			var f Attachment
			if err := rows.Scan(&f.ID, &f.MessageID, &f.Name, &f.MIME, &f.Size, &f.Path, &f.CreatedAt); err != nil {
				rows.Close()
				return fmt.Errorf("store: scan attachment: %w", err)
			}
			files = append(files, f)
		}
		rows.Close()
		msgs[i].Files = files
	}
	return nil
}

// AttachmentPath returns the on-disk location for a new attachment.
//
// Attachments are grouped by peer and day so that a day's worth of received
// screenshots stays together in the file manager.
//
// The name is made unique with the attachment id. Two files with the same
// name from the same peer on the same day must not share a path, or the
// second would overwrite the first.
func (s *Store) AttachmentPath(peerName, filename, id string, now time.Time) (string, error) {
	safePeer := sanitizeSegment(peerName)
	if safePeer == "" {
		safePeer = "unknown"
	}
	dir := filepath.Join(s.root, "files", safePeer, now.Format("2006-01-02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("store: create attachment dir: %w", err)
	}
	base := sanitizeSegment(filename)
	if base == "" {
		base = "file"
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = "file"
	}
	unique := sanitizeSegment(id)
	if unique != "" {
		base = stem + "-" + unique + ext
	}
	return filepath.Join(dir, base), nil
}

// WriteAttachment writes bytes to an attachment path and returns its size.
func WriteAttachment(path string, data []byte) (int64, error) {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return 0, fmt.Errorf("store: write attachment: %w", err)
	}
	return int64(len(data)), nil
}

// sanitizeSegment makes a string safe to use as a single path component.
func sanitizeSegment(in string) string {
	in = strings.TrimSpace(in)
	in = strings.ReplaceAll(in, string(filepath.Separator), "_")
	in = strings.ReplaceAll(in, "/", "_")
	in = strings.ReplaceAll(in, "\\", "_")
	in = strings.ReplaceAll(in, "..", "_")
	in = strings.ReplaceAll(in, ":", "_")
	in = strings.Trim(in, ".")
	if len(in) > 80 {
		in = in[:80]
	}
	return in
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
