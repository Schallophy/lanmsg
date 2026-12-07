package app

import (
	"context"
	gosync "sync"

	"lanmsg/internal/protocol"
	"lanmsg/internal/record"
	"lanmsg/internal/store"
	syncer "lanmsg/internal/sync"
	"lanmsg/internal/transport"
)

// sender is one session's outgoing queue.
//
// Records go through it one at a time. A burst of images used to start a
// goroutine per record, each holding the whole attachment and its base64
// encoding; a few hundred images took hundreds of megabytes. Sending one at
// a time bounds the memory to a single record, whatever the burst.
type sender struct {
	sess *transport.Session
	st   *store.Store
	ctx  context.Context

	mu     gosync.Mutex
	queue  []record.Record
	active bool
}

// enqueue adds a record to the queue and starts the pump if it is idle.
func (s *sender) enqueue(rec record.Record) {
	s.mu.Lock()
	s.queue = append(s.queue, rec)
	start := !s.active
	if start {
		s.active = true
	}
	s.mu.Unlock()

	if start {
		go s.pump()
	}
}

// pump sends queued records until the queue is empty.
func (s *sender) pump() {
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			s.active = false
			s.mu.Unlock()
			return
		}
		rec := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()

		s.send(rec)
	}
}

// send encodes and writes one record with its attachments.
//
// The bytes are read, encoded and released here, so only one record's worth
// is held at a time.
func (s *sender) send(rec record.Record) {
	msg := syncer.Message{
		Kind:    syncer.KindRecords,
		Records: []record.Record{rec},
	}
	// Read the bytes here, send, and let them go: the next record reuses the
	// memory rather than a second copy of the first still being alive.
	if s.st != nil {
		if atts, err := s.st.Attachments(s.ctx, rec.ID); err == nil && len(atts) > 0 {
			msg.Links = append(msg.Links, syncer.Link{Record: rec.ID, Attachments: atts})
			data := make(map[string][]byte, len(atts))
			for _, att := range atts {
				b, err := s.st.AttachmentBytes(s.ctx, att.Hash)
				if err != nil {
					continue
				}
				data[att.Hash] = b
			}
			if len(data) > 0 {
				msg.Attachments = data
			}
		}
	}

	payload, err := syncer.Encode(msg)
	if err != nil {
		return
	}
	s.sess.Write(protocol.Frame{Type: protocol.TypeRecord, Payload: payload})
}
