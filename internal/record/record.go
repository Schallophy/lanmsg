// Package record defines the shared log's entries.
//
// Every node writes to the same log. A record is identified by the pair
// (origin, seq): the node that wrote it, and that node's own sequence
// number. The pair is globally unique without any coordination, which is
// what lets the log be replicated without a server.
//
// Records are never edited. A deletion is a record too: a tombstone that
// names the record it removes. That way a deletion travels to every node
// and the deleted content cannot come back.
package record

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
)

// Kind is what a record holds.
type Kind string

// Record kinds.
const (
	// KindText is a text message.
	KindText Kind = "text"
	// KindImage is a message with images inline.
	KindImage Kind = "image"
	// KindFile is a message that is a file on its own.
	KindFile Kind = "file"
	// KindDelete is a tombstone: it removes the record it names.
	KindDelete Kind = "delete"
	// KindRestore undoes a tombstone.
	KindRestore Kind = "restore"
)

// Valid reports whether the kind is one this version understands.
func (k Kind) Valid() bool {
	switch k {
	case KindText, KindImage, KindFile, KindDelete, KindRestore:
		return true
	}
	return false
}

// ID identifies a record: the node that wrote it and its sequence number.
type ID struct {
	// Origin is the node id of the writer.
	Origin string
	// Seq is the writer's own sequence number, starting at 1.
	Seq uint64
}

// Zero reports whether the id is unset.
func (id ID) Zero() bool { return id.Origin == "" && id.Seq == 0 }

// String renders the id as "origin:seq".
func (id ID) String() string { return fmt.Sprintf("%s:%d", id.Origin, id.Seq) }

// Compare orders two ids by origin, then by sequence.
func (id ID) Compare(other ID) int {
	if id.Origin != other.Origin {
		if id.Origin < other.Origin {
			return -1
		}
		return 1
	}
	switch {
	case id.Seq < other.Seq:
		return -1
	case id.Seq > other.Seq:
		return 1
	}
	return 0
}

// Less reports whether id sorts before other.
func (id ID) Less(other ID) bool { return id.Compare(other) < 0 }

// Attachment names a file that belongs to a record.
type Attachment struct {
	// Hash is the sha256 of the content, in lowercase hex.
	Hash string `json:"hash"`
	// Name is the original file name.
	Name string `json:"name"`
	// MIME is the content type.
	MIME string `json:"mime"`
	// Size is the length in bytes.
	Size int64 `json:"size"`
}

// Record is one entry in the shared log.
type Record struct {
	// ID identifies the record.
	ID ID `json:"id"`
	// Lamport is the logical clock. It orders records across nodes.
	Lamport uint64 `json:"lamport"`
	// Author is the Ed25519 public key of the writer.
	Author []byte `json:"author"`
	// Kind is what the record holds.
	Kind Kind `json:"kind"`
	// Body is the encrypted payload.
	Body []byte `json:"body"`
	// ReplyTo names the record this one replies to. It may be unset.
	ReplyTo *ID `json:"replyTo,omitempty"`
	// At is the wall clock time, for display only. It does not order records.
	At int64 `json:"at"`
	// Signature covers the fields above.
	Signature []byte `json:"signature"`
}

// SigningBytes returns the bytes a signature covers.
//
// The body is included so that a record's content cannot be swapped after
// it was written.
func (r Record) SigningBytes() []byte {
	buf := make([]byte, 0, 128+len(r.Body))
	buf = append(buf, r.ID.Origin...)
	buf = binary.BigEndian.AppendUint64(buf, r.ID.Seq)
	buf = binary.BigEndian.AppendUint64(buf, r.Lamport)
	buf = append(buf, r.Kind...)
	buf = append(buf, r.Author...)
	if r.ReplyTo != nil {
		buf = append(buf, r.ReplyTo.Origin...)
		buf = binary.BigEndian.AppendUint64(buf, r.ReplyTo.Seq)
	} else {
		buf = append(buf, 0xff)
	}
	buf = binary.BigEndian.AppendUint64(buf, uint64(r.At))
	buf = append(buf, r.Body...)
	return buf
}

// DeleteTarget returns the record a tombstone names.
//
// It returns false for a record that is not a tombstone.
func (r Record) DeleteTarget() (ID, bool) {
	if r.Kind != KindDelete && r.Kind != KindRestore {
		return ID{}, false
	}
	// The target is carried in the body, so that one record kind covers
	// both deleting and restoring.
	var target ID
	if err := decodeTarget(r.Body, &target); err != nil {
		return ID{}, false
	}
	return target, true
}

// Sort orders records into the log's global order.
//
// The order is by logical clock, then by origin, then by sequence. Every
// node computes the same order, so no negotiation is needed.
func Sort(records []Record) {
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.Lamport != b.Lamport {
			return a.Lamport < b.Lamport
		}
		return a.ID.Less(b.ID)
	})
}

// Errors returned by this package.
var (
	ErrBadTarget = errors.New("record: malformed delete target")
)

// encodeTarget writes a delete target into a body.
func encodeTarget(target ID) []byte {
	buf := make([]byte, 0, len(target.Origin)+8)
	buf = append(buf, target.Origin...)
	buf = binary.BigEndian.AppendUint64(buf, target.Seq)
	return buf
}

// decodeTarget reads a delete target from a body.
func decodeTarget(body []byte, out *ID) error {
	if len(body) < 9 {
		return ErrBadTarget
	}
	// The origin length is implied by the remaining bytes.
	originLen := len(body) - 8
	out.Origin = string(body[:originLen])
	out.Seq = binary.BigEndian.Uint64(body[originLen:])
	return nil
}

// EncodeTarget writes a delete target into a body. It is used when a node
// writes a tombstone.
func EncodeTarget(target ID) []byte { return encodeTarget(target) }

// HashOf returns the content hash of some bytes.
//
// Attachments are addressed by this hash, so that the same content stored
// twice takes one copy.
func HashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
