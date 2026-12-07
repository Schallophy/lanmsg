// Package sync implements the exchange that fills in a node's gaps.
//
// A node works out what it is missing by comparing its vector clock with the
// peer's. It then asks for exactly those records, and sends back what the
// peer is missing.
package sync

import (
	"context"
	"fmt"

	"lanmsg/internal/record"
	"lanmsg/internal/store"
	"lanmsg/internal/vclock"
)

// Peer is the other end of a sync exchange.
type Peer interface {
	// Send delivers a message to the peer.
	Send(ctx context.Context, msg Message) error
}

// Message is what travels between nodes.
type Message struct {
	// Kind says what the message is.
	Kind Kind
	// Clock is the sender's vector clock. It is set on a hello.
	Clock vclock.Clock
	// Records are the records being sent.
	Records []record.Record
	// Links says which attachments belong to which record.
	//
	// The bytes themselves travel once per hash, in Attachments; this says
	// which of them to hang on which record.
	Links []Link
	// Attachments are the attachment bytes, keyed by content hash.
	Attachments map[string][]byte
	// Ranges says which records the sender wants.
	Ranges []vclock.Range
}

// Link ties a record to its attachments.
type Link struct {
	Record      record.ID
	Attachments []record.Attachment
}

// AttachmentsFor returns the attachments that belong to a record.
func (m Message) AttachmentsFor(id record.ID) []record.Attachment {
	for _, l := range m.Links {
		if l.Record == id {
			return l.Attachments
		}
	}
	return nil
}

// Kind is the type of a sync message.
type Kind string

// Message kinds.
const (
	// KindHello carries the sender's clock and node details.
	KindHello Kind = "hello"
	// KindRequest asks for the records in Ranges.
	KindRequest Kind = "request"
	// KindRecords carries records and their attachments.
	KindRecords Kind = "records"
)

// Service performs the sync exchange.
type Service struct {
	store *store.Store
}

// New creates a sync service.
func New(st *store.Store) *Service {
	return &Service{store: st}
}

// Hello builds the greeting a node sends when a connection opens.
func (s *Service) Hello(ctx context.Context) (Message, error) {
	clock, err := s.store.Clock(ctx)
	if err != nil {
		return Message{}, err
	}
	return Message{Kind: KindHello, Clock: clock}, nil
}

// Handle processes a message from a peer and returns the reply.
//
// The reply is empty when there is nothing to send.
func (s *Service) Handle(ctx context.Context, msg Message, reply Peer) (Message, error) {
	switch msg.Kind {
	case KindHello:
		// The peer told us what it has. We work out what it is missing
		// from us, and ask for what we are missing from it.
		mine, err := s.store.Clock(ctx)
		if err != nil {
			return Message{}, err
		}
		out := Message{Kind: KindRequest, Ranges: mine.Missing(msg.Clock)}
		if err := reply.Send(ctx, out); err != nil {
			return Message{}, err
		}
		// The peer also wants what we have that it lacks.
		wanted := msg.Clock.Missing(mine)
		if len(wanted) == 0 {
			return Message{}, nil
		}
		return s.Collect(ctx, wanted)

	case KindRequest:
		return s.Collect(ctx, msg.Ranges)

	case KindRecords:
		// Records that arrive are the peer's answer to a request.
		return Message{}, nil
	}
	return Message{}, fmt.Errorf("sync: 未知的消息类型 %q", msg.Kind)
}

// Collect gathers the records in the given ranges, with their attachments.
func (s *Service) Collect(ctx context.Context, ranges []vclock.Range) (Message, error) {
	out := Message{Kind: KindRecords}
	attachments := map[string][]byte{}

	for _, r := range ranges {
		records, err := s.store.RecordsFrom(ctx, r.Origin, r.From, r.To)
		if err != nil {
			return Message{}, err
		}
		for _, rec := range records {
			atts, err := s.store.Attachments(ctx, rec.ID)
			if err != nil {
				return Message{}, err
			}
			if len(atts) > 0 {
				out.Links = append(out.Links, Link{Record: rec.ID, Attachments: atts})
			}
			for _, att := range atts {
				if _, ok := attachments[att.Hash]; ok {
					continue
				}
				data, err := s.store.AttachmentBytes(ctx, att.Hash)
				if err != nil {
					continue
				}
				attachments[att.Hash] = data
			}
			out.Records = append(out.Records, rec)
		}
	}
	if len(attachments) > 0 {
		out.Attachments = attachments
	}
	return out, nil
}
