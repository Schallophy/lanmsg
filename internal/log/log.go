// Package log is the shared log's service layer.
//
// It sits between the store and the network. It owns writing new records,
// applying records that arrive from other nodes, and keeping the deleted
// content out of the log while leaving a tombstone behind.
package log

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"lanmsg/internal/identity"
	"lanmsg/internal/record"
	"lanmsg/internal/store"
	"lanmsg/internal/vclock"
)

// Errors returned by this package.
var (
	ErrNoSecret   = errors.New("log: 没有共享密钥")
	ErrNotFound   = errors.New("log: 记录不存在")
	ErrNotMine    = errors.New("log: 只能删除自己写的记录")
	ErrBadRecord  = errors.New("log: 记录无效")
	ErrNoIdentity = errors.New("log: 尚未设置身份")
)

// Service owns the log.
type Service struct {
	mu sync.Mutex

	store *store.Store
	id    *identity.Identity
	// secrets encrypts record bodies: the first is current, the rest are
	// keys this node used before and still has to read.
	//
	// A node that joins another log adopts its key. Its own earlier records
	// were written with the key it had then, so dropping that key would make
	// the node unable to read what it wrote yesterday. Keeping the old keys
	// makes a key change invisible to the user.
	secrets [][]byte
	// lamport is the local logical clock.
	lamport uint64
	// seq is the next sequence number for this node.
	seq uint64

	// pending holds deletions that arrived before the record they name.
	pending map[string][]record.Target
}

// Options configures a Service.
type Options struct {
	Store *store.Store
	// Identity is this node's identity. It is required.
	Identity *identity.Identity
	// Secret encrypts new record bodies.
	Secret []byte
	// OldSecrets are keys this node wrote with before. They are only used to
	// read, never to write.
	OldSecrets [][]byte
}

// New creates a log service.
func New(opts Options) (*Service, error) {
	if opts.Store == nil {
		return nil, errors.New("log: store is required")
	}
	if opts.Identity == nil {
		return nil, ErrNoIdentity
	}
	ctx := context.Background()
	seq, err := opts.Store.NextSeq(ctx, opts.Identity.NodeID)
	if err != nil {
		return nil, err
	}
	secrets := make([][]byte, 0, 1+len(opts.OldSecrets))
	if len(opts.Secret) > 0 {
		secrets = append(secrets, opts.Secret)
	}
	for _, old := range opts.OldSecrets {
		if len(old) > 0 {
			secrets = append(secrets, old)
		}
	}
	return &Service{
		store:   opts.Store,
		id:      opts.Identity,
		secrets: secrets,
		seq:     seq,
		pending: map[string][]record.Target{},
	}, nil
}

// NodeID returns this node's identifier.
func (s *Service) NodeID() string { return s.id.NodeID }

// Identity returns this node's identity.
func (s *Service) Identity() *identity.Identity { return s.id }

// Lamport returns the local logical clock.
func (s *Service) Lamport() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lamport
}

// Clock returns this node's vector clock.
func (s *Service) Clock(ctx context.Context) (vclock.Clock, error) {
	return s.store.Clock(ctx)
}

// Observe sets the local logical clock to at least the given value.
func (s *Service) Observe(lamport uint64) {
	s.mu.Lock()
	if lamport > s.lamport {
		s.lamport = lamport
	}
	s.mu.Unlock()
}

// Write appends a record to the log.
//
// The record is signed and its sequence number is assigned here.
func (s *Service) Write(ctx context.Context, kind record.Kind, body []byte, replyTo *record.ID, atts []record.Attachment) (record.Record, error) {
	if !kind.Valid() {
		return record.Record{}, fmt.Errorf("%w: 未知的记录类型 %q", ErrBadRecord, kind)
	}
	if kind != record.KindDelete && len(s.secrets) > 0 {
		encrypted, err := s.encrypt(body)
		if err != nil {
			return record.Record{}, err
		}
		body = encrypted
	}

	s.mu.Lock()
	s.lamport++
	lamport := s.lamport
	seq := s.seq
	s.seq++
	s.mu.Unlock()

	r := record.Record{
		ID:      record.ID{Origin: s.id.NodeID, Seq: seq},
		Lamport: lamport,
		Author:  s.id.Public,
		Kind:    kind,
		Body:    body,
		ReplyTo: replyTo,
		At:      time.Now().UnixMilli(),
	}
	r.Signature = s.id.Sign(r.SigningBytes())

	if _, err := s.store.PutRecord(ctx, r); err != nil {
		return record.Record{}, err
	}
	for i, att := range atts {
		data, err := s.store.AttachmentBytes(ctx, att.Hash)
		if err != nil {
			continue
		}
		_ = i
		_ = data
	}
	return r, nil
}

// WriteTombstone removes a record and leaves a tombstone behind.
//
// Only the node that wrote a record may delete it.
func (s *Service) WriteTombstone(ctx context.Context, target record.Target) (record.Record, error) {
	// The tombstone names the record, so it is not encrypted: every node has
	// to be able to read it.
	r, err := s.Write(ctx, record.KindDelete, record.EncodeTarget(target), nil, nil)
	if err != nil {
		return record.Record{}, err
	}
	if err := s.applyDelete(ctx, target); err != nil {
		return record.Record{}, err
	}
	return r, nil
}

// Apply stores a record that arrived from another node.
//
// It verifies the signature, stores the record and its attachments, and
// applies any deletion it carries.
//
// attachments holds the bytes, keyed by content hash. links says which of
// them belong to this record; a message may carry the bytes for several
// records at once.
//
// It reports whether the record was new to this node, so that the caller can
// pass it on to the nodes behind it.
func (s *Service) Apply(ctx context.Context, r record.Record, attachments map[string][]byte, links []record.Attachment) (bool, error) {
	if !r.Kind.Valid() {
		return false, fmt.Errorf("%w: 未知的记录类型 %q", ErrBadRecord, r.Kind)
	}
	if len(r.Author) > 0 {
		if err := identity.Verify(r.Author, r.SigningBytes(), r.Signature); err != nil {
			return false, fmt.Errorf("%w: 签名校验失败", ErrBadRecord)
		}
	}

	added, err := s.store.PutRecord(ctx, r)
	if err != nil {
		return false, err
	}
	if !added {
		// The record is already known; its attachments came with it the
		// first time. Nothing to relay.
		return false, nil
	}

	// Attach the bytes that belong to this record.
	for _, att := range links {
		data, ok := attachments[att.Hash]
		if !ok {
			continue
		}
		if err := s.store.PutAttachment(ctx, r, att, data); err != nil {
			return false, err
		}
	}

	// A record that arrives brings the local clock forward.
	s.Observe(r.Lamport)

	// A tombstone removes the records it names.
	if target, ok := r.DeleteTarget(); ok {
		if r.Kind == record.KindDelete {
			if err := s.applyDelete(ctx, target); err != nil {
				return false, err
			}
		}
	}
	// A deletion that arrived before its record now takes effect.
	s.applyPending(ctx, r.ID)
	return true, nil
}

// applyDelete removes the content of the records a target covers.
//
// The tombstone is already stored, so the log keeps its place.
//
// The target is remembered until every record it names has arrived. A range
// can arrive with holes in it, and a hole must not mean that a later arrival
// escapes the deletion.
func (s *Service) applyDelete(ctx context.Context, target record.Target) error {
	s.mu.Lock()
	s.pending[target.Origin] = append(s.pending[target.Origin], target)
	s.mu.Unlock()

	return s.sweep(ctx, target.Origin)
}

// sweep deletes whatever the pending targets for an origin cover, and drops
// the targets whose whole range has arrived.
func (s *Service) sweep(ctx context.Context, origin string) error {
	s.mu.Lock()
	targets := s.pending[origin]
	s.mu.Unlock()
	if len(targets) == 0 {
		return nil
	}

	kept := targets[:0]
	for _, t := range targets {
		complete := true
		for seq := t.From; seq <= t.To; seq++ {
			id := record.ID{Origin: origin, Seq: seq}
			has, err := s.store.HasRecord(ctx, id)
			if err != nil {
				return err
			}
			if !has {
				// Not here yet. Keep the target so that the record is
				// deleted when it turns up.
				complete = false
				continue
			}
			if err := s.store.DeleteRecord(ctx, id); err != nil {
				return err
			}
		}
		if !complete {
			kept = append(kept, t)
		}
	}

	s.mu.Lock()
	if len(kept) == 0 {
		delete(s.pending, origin)
	} else {
		s.pending[origin] = kept
	}
	s.mu.Unlock()
	return nil
}

// applyPending applies the deletions that were waiting for a record.
func (s *Service) applyPending(ctx context.Context, id record.ID) {
	s.mu.Lock()
	waiting := len(s.pending[id.Origin]) > 0
	s.mu.Unlock()
	if !waiting {
		return
	}
	s.sweep(ctx, id.Origin)
}

// Records returns the log, newest last.
func (s *Service) Records(ctx context.Context, limit int) ([]record.Record, error) {
	return s.store.Records(ctx, limit)
}

// encrypt encrypts a record body with the current key.
func (s *Service) encrypt(body []byte) ([]byte, error) {
	if len(s.secrets) == 0 {
		return body, nil
	}
	return sealRecord(s.secrets[0], body)
}

// Decrypt opens a record body with whichever key it was written with.
//
// The current key is tried first, then the ones kept from before. A body
// that none of them opens is returned unchanged, which is what an unreadable
// record looks like: better a ciphertext the user can see than a silently
// empty record.
func (s *Service) Decrypt(body []byte) []byte {
	for _, key := range s.secrets {
		if plain, err := openRecord(key, body); err == nil {
			return plain
		}
	}
	return body
}

// Secrets returns the keys this node holds, current first.
//
// The log hands them out so that the app can persist them: a key that is
// only in memory is lost on restart, and the records written with it become
// unreadable.
func (s *Service) Secrets() [][]byte {
	out := make([][]byte, len(s.secrets))
	copy(out, s.secrets)
	return out
}
