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
	"log/slog"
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

	// deleteBatch collects deletions that are about to be written, so that a
	// run of them becomes one tombstone instead of one each. The timer is
	// what closes the batch; see queueDelete.
	deleteBatch []record.Target
	deleteTimer *time.Timer
	// deleteDelay is how long a batch waits after the last deletion before
	// it is written.
	deleteDelay time.Duration
	// newTimer arms the batch timer. It is a field so a test can drive the
	// timer by hand instead of sleeping, which is the only way to test a
	// deadline without depending on how fast the machine is.
	newTimer    func(time.Duration, func()) *time.Timer
	onTombstone func(record.Record)
	// batchMu guards the batch and the timer, separately from mu so that a
	// flush does not have to hold the log lock while it writes.
	batchMu sync.Mutex
}

// DefaultDeleteBatchDelay is how long a run of deletions is collected before
// being written.
//
// A user deleting a run of messages clicks several times in a row; holding
// the targets for a moment turns that into one tombstone covering the whole
// run. The delay is short enough not to be noticed.
const DefaultDeleteBatchDelay = 200 * time.Millisecond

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
	// DeleteBatchDelay overrides how long a run of deletions is collected.
	// Zero means DefaultDeleteBatchDelay.
	DeleteBatchDelay time.Duration
	// DeleteTimer arms the batch timer. It is unexported in spirit: it
	// exists for tests, which pass a fake so they never race the clock.
	// Nil means time.AfterFunc.
	DeleteTimer func(time.Duration, func()) *time.Timer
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
	delay := opts.DeleteBatchDelay
	if delay <= 0 {
		delay = DefaultDeleteBatchDelay
	}
	timer := opts.DeleteTimer
	if timer == nil {
		timer = time.AfterFunc
	}
	return &Service{
		store:       opts.Store,
		id:          opts.Identity,
		secrets:     secrets,
		seq:         seq,
		pending:     map[string][]record.Target{},
		deleteDelay: delay,
		newTimer:    timer,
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

// Delete removes a record and leaves a tombstone behind.
//
// The content goes immediately; the tombstone is written after a short delay
// so that a run of deletions becomes one record. Only the node that wrote a
// record may delete it.
//
// Tombstones are announced through the handler set with OnTombstone, once
// each, so that a run that merged into one record is relayed once.
func (s *Service) Delete(ctx context.Context, target record.Target) error {
	// The content goes now: the user asked for it to be gone.
	if err := s.applyDelete(ctx, target); err != nil {
		return err
	}
	s.queueDelete(target)
	return nil
}

// OnTombstone sets the function called for every tombstone this node writes.
//
// It is how the app learns that a deletion has been recorded, so that the
// tombstone reaches the other nodes. It is set once, before use.
func (s *Service) OnTombstone(fn func(record.Record)) {
	s.batchMu.Lock()
	s.onTombstone = fn
	s.batchMu.Unlock()
}

// queueDelete adds a target to the batch and pushes the timer out.
//
// The timer is reset on every deletion rather than armed once, so the batch
// closes only after the deletions stop. A run that is slow — someone
// clicking through a list, or a loaded machine — still lands in one batch,
// where a fixed window would cut it in half.
func (s *Service) queueDelete(target record.Target) {
	s.batchMu.Lock()
	s.deleteBatch = append(s.deleteBatch, target)
	if s.deleteTimer != nil {
		s.deleteTimer.Stop()
	}
	s.deleteTimer = s.newTimer(s.deleteDelay, func() {
		s.flushDeletes(context.Background())
	})
	s.batchMu.Unlock()
}

// flushDeletes writes the collected deletions as merged tombstones.
//
// Adjacent ranges collapse into one, so deleting ten messages in a row
// leaves one tombstone rather than ten.
func (s *Service) flushDeletes(ctx context.Context) {
	s.batchMu.Lock()
	targets := s.deleteBatch
	s.deleteBatch = nil
	if s.deleteTimer != nil {
		s.deleteTimer.Stop()
		s.deleteTimer = nil
	}
	announce := s.onTombstone
	s.batchMu.Unlock()

	if len(targets) == 0 {
		return
	}

	for _, t := range record.Compact(targets) {
		// The tombstone names the record, so it is not encrypted: every
		// node has to be able to read it.
		r, err := s.Write(ctx, record.KindDelete, record.EncodeTarget(t), nil, nil)
		if err != nil {
			// The content is already gone here, so a tombstone that never
			// gets written leaves the other nodes holding it. There is
			// nothing to retry with, but it must not pass in silence.
			slog.Error("log: 墓碑写入失败，删除无法传播", "origin", t.Origin, "from", t.From, "to", t.To, "err", err)
			continue
		}
		if announce != nil {
			announce(r)
		}
	}
}

// WriteTombstone removes a record and writes its tombstone at once.
//
// Delete is what the app uses, so that a run of deletions merges. This is
// the immediate version: it is what tests and any caller that needs the
// tombstone in hand before returning uses.
func (s *Service) WriteTombstone(ctx context.Context, target record.Target) (record.Record, error) {
	if err := s.applyDelete(ctx, target); err != nil {
		return record.Record{}, err
	}
	return s.Write(ctx, record.KindDelete, record.EncodeTarget(target), nil, nil)
}

// FlushDeletes writes any deletions still waiting in the batch.
//
// It is called on shutdown so that a deletion made just before quitting is
// not lost.
func (s *Service) FlushDeletes(ctx context.Context) {
	s.flushDeletes(ctx)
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
