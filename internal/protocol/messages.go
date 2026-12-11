package protocol

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
)

// NoticeCode describes why a peer refused or ended a connection.
type NoticeCode string

// Notice codes.
const (
	NoticeDenied       NoticeCode = "denied"         // peer rejected the connection request
	NoticeKeyMismatch  NoticeCode = "key-mismatch"   // shared secret differs
	NoticeProtocolErr  NoticeCode = "protocol-error" // malformed frame
	NoticeShutdown     NoticeCode = "shutdown"       // peer is going away
	NoticeIncompatible NoticeCode = "incompatible"   // version mismatch
)

// Notice is a human-readable out-of-band message.
type Notice struct {
	Code    NoticeCode `json:"code"`
	Message string     `json:"message"`
}

// Hello is the handshake offer sent by the connecting node.
//
// The fingerprint lets a node show the user which secret is in use, and
// confirms both sides hold the same secret without transmitting it.
type Hello struct {
	Version     uint8  `json:"version"`
	NodeID      string `json:"nodeId"`
	Name        string `json:"name"`
	Platform    string `json:"platform"`
	Fingerprint string `json:"fingerprint"`
	Nonce       []byte `json:"nonce"`
	Proof       []byte `json:"proof"`
	// HasSecret says the sender already holds a shared secret.
	HasSecret bool `json:"hasSecret,omitempty"`
	// Records is how many records the sender holds.
	//
	// It decides which side keeps its key when two nodes with different keys
	// meet: the one with more history is the log, and the other joins it.
	// Without it both ask each other, each adopts the other's key, and the
	// two end up with different keys while both think they joined.
	Records int `json:"records,omitempty"`
	// Probe says the sender is only asking who is there.
	//
	// A probe answers with the receiver's identity and nothing else. It does
	// not ask the user for approval, because a probe is not a request to
	// join: it is how a node finds out whether a machine runs lanmsg at all.
	// Without it, sweeping a tailnet full of machines would ask the user
	// about every one of them.
	Probe bool `json:"probe,omitempty"`
}

// HelloAck is the handshake response.
//
// A server that needs the user to approve the connection sends one ack with
// Pending set, then a second ack with the real verdict once the user has
// answered.
type HelloAck struct {
	Accepted bool `json:"accepted"`
	// Pending means the server is waiting for the user to approve. The
	// client should keep the connection open and wait for another ack.
	Pending     bool   `json:"pending,omitempty"`
	Version     uint8  `json:"version"`
	NodeID      string `json:"nodeId"`
	Name        string `json:"name"`
	Platform    string `json:"platform"`
	Fingerprint string `json:"fingerprint"`
	Nonce       []byte `json:"nonce"`
	Proof       []byte `json:"proof"`
	Reason      string `json:"reason,omitempty"`
	// HasSecret says the server holds a shared secret, so a client without
	// one can ask for it.
	HasSecret bool `json:"hasSecret,omitempty"`
	// Invite is the server's invite code. It is set only when the server
	// accepts a pairing request.
	Invite string `json:"invite,omitempty"`
	// Records is how many records the server holds, for the same reason as
	// in Hello.
	Records int `json:"records,omitempty"`
	// Probe says this is the answer to a probe, not to a request to join.
	// The client closes the connection after reading it.
	Probe bool `json:"probe,omitempty"`
}

// TextPayload carries a plain-text message.
//
// Images are interleaved with the text through ImageToken placeholders so
// that text, emoji and images can appear in one message.
type TextPayload struct {
	Text string `json:"text"`
}

// ImageToken marks where an inline image sits inside a text message.
//
// Format: "[[img:<id>]]" where id is the attachment id.
const ImageTokenFormat = "[[img:%s]]"

// ImageToken renders the placeholder for the given attachment id.
func ImageToken(id string) string { return fmt.Sprintf(ImageTokenFormat, id) }

// ImagePayload carries an inline image that is not a separate file message.
type ImagePayload struct {
	// ID is the attachment id referenced by ImageToken.
	ID string `json:"id"`
	// Name is the original file name, used for the download extension.
	Name string `json:"name"`
	// MIME is the content type, e.g. "image/png".
	MIME string `json:"mime"`
	// Data is the encoded image bytes.
	Data []byte `json:"data"`
}

// FileMeta starts a file transfer.
type FileMeta struct {
	// ID is the attachment id.
	ID string `json:"id"`
	// Name is the original file name.
	Name string `json:"name"`
	// MIME is the content type.
	MIME string `json:"mime"`
	// Size is the total number of bytes that will follow.
	Size int64 `json:"size"`
}

// FileChunk carries a slice of a file's bytes.
type FileChunk struct {
	// ID is the attachment id this chunk belongs to.
	ID string `json:"id"`
	// Offset is the byte offset of Data within the file.
	Offset int64 `json:"offset"`
	// Data is the chunk payload.
	Data []byte `json:"data"`
}

// FileEnd marks the end of a file transfer.
type FileEnd struct {
	ID string `json:"id"`
}

// MarshalJSON encodes v as compact JSON.
func MarshalJSON(v any) ([]byte, error) { return json.Marshal(v) }

// UnmarshalJSON decodes JSON into v.
func UnmarshalJSON(data []byte, v any) error { return json.Unmarshal(data, v) }

// Uint32 is a helper for building binary payloads.
func Uint32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}
