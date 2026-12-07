package sync

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"lanmsg/internal/record"
	"lanmsg/internal/vclock"
)

// wire is the form a message takes on the network.
//
// It is plain JSON so that it can be carried inside an encrypted frame
// without any further encoding.
type wire struct {
	Kind        Kind              `json:"kind"`
	Clock       map[string]uint64 `json:"clock,omitempty"`
	Ranges      []wireRange       `json:"ranges,omitempty"`
	Records     []wireRecord      `json:"records,omitempty"`
	Attachments map[string]string `json:"attachments,omitempty"`
	Links       []wireLink        `json:"links,omitempty"`
}

// wireLink says which attachments hang on which record.
type wireLink struct {
	Origin string       `json:"origin"`
	Seq    uint64       `json:"seq"`
	Items  []wireAttach `json:"items"`
}

type wireAttach struct {
	Hash string `json:"hash"`
	Name string `json:"name,omitempty"`
	MIME string `json:"mime,omitempty"`
	Size int64  `json:"size"`
}

type wireRange struct {
	Origin string `json:"origin"`
	From   uint64 `json:"from"`
	To     uint64 `json:"to"`
}

type wireRecord struct {
	Origin    string `json:"origin"`
	Seq       uint64 `json:"seq"`
	Lamport   uint64 `json:"lamport"`
	Author    string `json:"author,omitempty"`
	Kind      string `json:"kind"`
	Body      string `json:"body,omitempty"`
	ReplyTo   string `json:"replyTo,omitempty"`
	At        int64  `json:"at"`
	Signature string `json:"signature,omitempty"`
}

// Encode serialises a message.
func Encode(msg Message) ([]byte, error) {
	w := wire{
		Kind:        msg.Kind,
		Clock:       map[string]uint64(msg.Clock),
		Attachments: map[string]string{},
	}
	for origin, seq := range msg.Clock {
		w.Clock[origin] = seq
	}
	for _, r := range msg.Ranges {
		w.Ranges = append(w.Ranges, wireRange{Origin: r.Origin, From: r.From, To: r.To})
	}
	for _, rec := range msg.Records {
		wr := wireRecord{
			Origin:    rec.ID.Origin,
			Seq:       rec.ID.Seq,
			Lamport:   rec.Lamport,
			Author:    base64.StdEncoding.EncodeToString(rec.Author),
			Kind:      string(rec.Kind),
			Body:      base64.StdEncoding.EncodeToString(rec.Body),
			At:        rec.At,
			Signature: base64.StdEncoding.EncodeToString(rec.Signature),
		}
		if rec.ReplyTo != nil {
			wr.ReplyTo = rec.ReplyTo.String()
		}
		w.Records = append(w.Records, wr)
	}
	for hash, data := range msg.Attachments {
		w.Attachments[hash] = base64.StdEncoding.EncodeToString(data)
	}
	for _, link := range msg.Links {
		wl := wireLink{Origin: link.Record.Origin, Seq: link.Record.Seq}
		for _, a := range link.Attachments {
			wl.Items = append(wl.Items, wireAttach{
				Hash: a.Hash, Name: a.Name, MIME: a.MIME, Size: a.Size,
			})
		}
		w.Links = append(w.Links, wl)
	}
	if len(w.Clock) == 0 {
		w.Clock = nil
	}
	if len(w.Attachments) == 0 {
		w.Attachments = nil
	}
	return json.Marshal(w)
}

// Decode reads a message.
//
// A malformed message yields an error rather than a partial result.
func Decode(data []byte) (Message, error) {
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return Message{}, fmt.Errorf("sync: decode: %w", err)
	}

	msg := Message{
		Kind:        w.Kind,
		Clock:       vclock.New(),
		Attachments: map[string][]byte{},
	}
	for origin, seq := range w.Clock {
		msg.Clock.Set(origin, seq)
	}
	for _, r := range w.Ranges {
		msg.Ranges = append(msg.Ranges, vclock.Range{Origin: r.Origin, From: r.From, To: r.To})
	}
	for _, wr := range w.Records {
		rec := record.Record{
			ID:      record.ID{Origin: wr.Origin, Seq: wr.Seq},
			Lamport: wr.Lamport,
			Kind:    record.Kind(wr.Kind),
			At:      wr.At,
		}
		if wr.Author != "" {
			b, err := base64.StdEncoding.DecodeString(wr.Author)
			if err != nil {
				return Message{}, fmt.Errorf("sync: author: %w", err)
			}
			rec.Author = b
		}
		if wr.Body != "" {
			b, err := base64.StdEncoding.DecodeString(wr.Body)
			if err != nil {
				return Message{}, fmt.Errorf("sync: body: %w", err)
			}
			rec.Body = b
		}
		if wr.Signature != "" {
			b, err := base64.StdEncoding.DecodeString(wr.Signature)
			if err != nil {
				return Message{}, fmt.Errorf("sync: signature: %w", err)
			}
			rec.Signature = b
		}
		if wr.ReplyTo != "" {
			if id, ok := parseID(wr.ReplyTo); ok {
				rec.ReplyTo = &id
			}
		}
		msg.Records = append(msg.Records, rec)
	}
	for hash, b64 := range w.Attachments {
		data, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return Message{}, fmt.Errorf("sync: attachment %s: %w", hash, err)
		}
		msg.Attachments[hash] = data
	}
	if len(msg.Attachments) == 0 {
		msg.Attachments = nil
	}
	for _, link := range w.Links {
		id := record.ID{Origin: link.Origin, Seq: link.Seq}
		out := Link{Record: id}
		for _, a := range link.Items {
			out.Attachments = append(out.Attachments, record.Attachment{
				Hash: a.Hash, Name: a.Name, MIME: a.MIME, Size: a.Size,
			})
		}
		msg.Links = append(msg.Links, out)
	}
	return msg, nil
}

// parseID reads an id written by record.ID.String.
func parseID(s string) (record.ID, bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			var seq uint64
			if _, err := fmt.Sscanf(s[i+1:], "%d", &seq); err != nil {
				return record.ID{}, false
			}
			return record.ID{Origin: s[:i], Seq: seq}, true
		}
	}
	return record.ID{}, false
}
