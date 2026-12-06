// Package protocol defines the wire format spoken between lanmsg nodes.
//
// Every frame is a fixed 13-byte header followed by an optional payload:
//
//	magic(2) | ver(1) | type(1) | flags(1) | len(4) | crc32(4) | payload
//
// The CRC covers the payload only. Frames are sent over an already
// authenticated, encrypted stream, so the CRC is a cheap integrity check for
// transport-level corruption rather than a security measure.
package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

// Version is the protocol version carried in every frame header.
const Version uint8 = 1

// HeaderSize is the fixed size of the frame header in bytes.
const HeaderSize = 13

// MaxPayload is the largest payload a single frame may carry.
const MaxPayload = 8 << 20 // 8 MiB

var magic = [2]byte{'L', 'M'}

// ErrBadMagic is returned when a frame does not start with the lanmsg magic.
var ErrBadMagic = errors.New("protocol: bad magic")

// ErrBadVersion is returned when a frame carries an unsupported version.
var ErrBadVersion = errors.New("protocol: unsupported version")

// ErrTooLarge is returned when a frame announces a payload larger than MaxPayload.
var ErrTooLarge = errors.New("protocol: payload too large")

// ErrBadCRC is returned when the payload does not match its CRC.
var ErrBadCRC = errors.New("protocol: crc mismatch")

// Type identifies the kind of a frame.
type Type uint8

// Frame types.
const (
	TypeHello     Type = 1  // client -> server: handshake offer
	TypeHelloAck  Type = 2  // server -> client: handshake response
	TypeText      Type = 3  // a text message
	TypeImage     Type = 4  // an inline image message
	TypeFileMeta  Type = 5  // start of a file transfer
	TypeFileChunk Type = 6  // a chunk of a file transfer
	TypeFileEnd   Type = 7  // end of a file transfer
	TypeNotice    Type = 8  // out-of-band notice (peer denied, etc.)
	TypePing      Type = 9  // keepalive
	TypePong      Type = 10 // keepalive reply

	// The shared log frames.
	TypeSyncHello   Type = 11 // exchange vector clocks
	TypeSyncRequest Type = 12 // ask for records in a range
	TypeRecord      Type = 13 // one log record
	TypeAttachMeta  Type = 14 // start of an attachment transfer
	TypeAttachChunk Type = 15 // a chunk of an attachment
	TypeAttachEnd   Type = 16 // end of an attachment transfer
	TypePairRequest Type = 17 // ask a node to pair
	TypePairAccept  Type = 18 // accept a pairing request
	TypePairReject  Type = 19 // refuse a pairing request
)

func (t Type) String() string {
	switch t {
	case TypeHello:
		return "hello"
	case TypeHelloAck:
		return "hello-ack"
	case TypeText:
		return "text"
	case TypeImage:
		return "image"
	case TypeFileMeta:
		return "file-meta"
	case TypeFileChunk:
		return "file-chunk"
	case TypeFileEnd:
		return "file-end"
	case TypeNotice:
		return "notice"
	case TypePing:
		return "ping"
	case TypePong:
		return "pong"
	default:
		return fmt.Sprintf("unknown(%d)", uint8(t))
	}
}

// Frame is a decoded protocol frame.
type Frame struct {
	Type    Type
	Flags   uint8
	Payload []byte
}

// Encode serialises the frame, prefixing it with its header.
func (f Frame) Encode() []byte {
	buf := make([]byte, HeaderSize+len(f.Payload))
	buf[0], buf[1] = magic[0], magic[1]
	buf[2] = Version
	buf[3] = uint8(f.Type)
	buf[4] = f.Flags
	binary.BigEndian.PutUint32(buf[5:9], uint32(len(f.Payload)))
	binary.BigEndian.PutUint32(buf[9:13], crc32.ChecksumIEEE(f.Payload))
	copy(buf[HeaderSize:], f.Payload)
	return buf
}

// ReadFrame reads exactly one frame from r.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	if hdr[0] != magic[0] || hdr[1] != magic[1] {
		return Frame{}, ErrBadMagic
	}
	if hdr[2] != Version {
		return Frame{}, fmt.Errorf("%w: %d", ErrBadVersion, hdr[2])
	}
	n := binary.BigEndian.Uint32(hdr[5:9])
	if n > MaxPayload {
		return Frame{}, fmt.Errorf("%w: %d", ErrTooLarge, n)
	}
	want := binary.BigEndian.Uint32(hdr[9:13])
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, err
	}
	if crc32.ChecksumIEEE(payload) != want {
		return Frame{}, ErrBadCRC
	}
	return Frame{Type: Type(hdr[3]), Flags: hdr[4], Payload: payload}, nil
}

// WriteFrame writes one frame to w.
func WriteFrame(w io.Writer, f Frame) error {
	_, err := w.Write(f.Encode())
	return err
}
