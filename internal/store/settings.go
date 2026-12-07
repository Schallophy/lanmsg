package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// GetSetting reads a setting value. It returns "" when the key is absent.
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: get setting %q: %w", key, err)
	}
	return v, nil
}

// SetSetting writes a setting value.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("store: set setting %q: %w", key, err)
	}
	return nil
}

// Node is a node this one knows about.
type Node struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	PublicKey   []byte `json:"publicKey"`
	Fingerprint string `json:"fingerprint"`
	LastSeen    int64  `json:"lastSeen"`
}

// UpsertNode records a node.
func (s *Store) UpsertNode(ctx context.Context, n Node) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO nodes(id, name, public_key, fingerprint, last_seen) VALUES(?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    name = excluded.name,
    public_key = excluded.public_key,
    fingerprint = excluded.fingerprint,
    last_seen = excluded.last_seen`,
		n.ID, n.Name, n.PublicKey, n.Fingerprint, n.LastSeen)
	if err != nil {
		return fmt.Errorf("store: upsert node: %w", err)
	}
	return nil
}

// Nodes returns every known node.
func (s *Store) Nodes(ctx context.Context) ([]Node, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, public_key, fingerprint, last_seen FROM nodes ORDER BY name ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: nodes: %w", err)
	}
	defer rows.Close()

	var out []Node
	for rows.Next() {
		var n Node
		if err := rows.Scan(&n.ID, &n.Name, &n.PublicKey, &n.Fingerprint, &n.LastSeen); err != nil {
			return nil, fmt.Errorf("store: scan node: %w", err)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// SetNodeApproved records that the user accepted a node.
func (s *Store) SetNodeApproved(ctx context.Context, id string, approved bool) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		"node.approved."+id, boolString(approved))
	if err != nil {
		return fmt.Errorf("store: set node approved: %w", err)
	}
	return nil
}

// NodeApproved reports whether the user accepted a node.
func (s *Store) NodeApproved(ctx context.Context, id string) (bool, error) {
	v, err := s.GetSetting(ctx, "node.approved."+id)
	if err != nil {
		return false, err
	}
	return v == "1", nil
}

// boolString renders a bool as a setting value.
func boolString(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// ForgetNode removes a known node and the fact that it was approved.
func (s *Store) ForgetNode(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: forget node: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, "node.approved."+id); err != nil {
		return fmt.Errorf("store: forget approval: %w", err)
	}
	return tx.Commit()
}
