package main

import (
	"context"
	"fmt"
	"sync"

	"lanmsg/internal/app"
	"lanmsg/internal/buildinfo"
	"lanmsg/internal/record"
)

// Service is the object the frontend talks to.
//
// Every exported method becomes callable from JavaScript.
type Service struct {
	mu  sync.Mutex
	app *app.App

	// onEvent is set by the Wails event processor so that state changes can
	// be pushed to the frontend.
	onEvent func(name string, data any)
	// onAttachment makes a stored attachment fetchable by the webview.
	onAttachment func(id, path, mime string)
	// theme is the appearance the user picked.
	theme string
}

// NewService creates the GUI service.
func NewService() *Service {
	return &Service{}
}

// SetApp attaches the business layer.
func (s *Service) SetApp(a *app.App) {
	s.mu.Lock()
	s.app = a
	s.mu.Unlock()
}

// SetEventSink installs the callback used to push events to the frontend.
func (s *Service) SetEventSink(fn func(name string, data any)) {
	s.mu.Lock()
	s.onEvent = fn
	s.mu.Unlock()
}

// SetAttachmentSink installs the callback that makes an attachment
// fetchable by the webview.
func (s *Service) SetAttachmentSink(fn func(id, path, mime string)) {
	s.mu.Lock()
	s.onAttachment = fn
	s.mu.Unlock()
}

// registerAttachment makes an attachment fetchable.
func (s *Service) registerAttachment(id, path, mime string) {
	s.mu.Lock()
	fn := s.onAttachment
	s.mu.Unlock()
	if fn != nil {
		fn(id, path, mime)
	}
}

// emit pushes an event to the frontend.
func (s *Service) emit(name string, data any) {
	s.mu.Lock()
	fn := s.onEvent
	s.mu.Unlock()
	if fn != nil {
		fn(name, data)
	}
}

// Status is the top-of-window status summary.
type Status struct {
	NodeID          string `json:"nodeId"`
	NodeName        string `json:"nodeName"`
	Fingerprint     string `json:"fingerprint"`
	PublicFinger    string `json:"publicFingerprint"`
	HasSecret       bool   `json:"hasSecret"`
	InviteCode      string `json:"inviteCode"`
	AutoCopy        bool   `json:"autoCopy"`
	Port            int    `json:"port"`
	RecordCount     int    `json:"recordCount"`
	PeerCount       int    `json:"peerCount"`
	AttachmentBytes int64  `json:"attachmentBytes"`
	Version         string `json:"version"`
}

// Status returns the current status summary.
func (s *Service) Status() Status {
	a := s.app
	if a == nil {
		return Status{}
	}
	id, name := a.Identity()
	st := Status{
		NodeID:       id,
		NodeName:     name,
		Fingerprint:  a.Fingerprint(),
		PublicFinger: a.PublicFingerprint(),
		HasSecret:    a.HasSecret(),
		InviteCode:   a.InviteCode(),
		AutoCopy:     a.AutoCopyEnabled(),
		Port:         a.Port(),
		Version:      buildinfo.String(),
	}
	if peers := a.Peers(); peers != nil {
		st.PeerCount = len(peers)
	}
	return st
}

// Peers returns the known peers.
func (s *Service) Peers() []app.PeerView {
	a := s.app
	if a == nil {
		return nil
	}
	return a.Peers()
}

// Records returns the shared log.
//
// The whole log is returned; the frontend filters it.
func (s *Service) Records(limit int) []app.MessageView {
	a := s.app
	if a == nil {
		return nil
	}
	views, err := a.Records(limit)
	if err != nil {
		return nil
	}
	// The attachments must be fetchable before the view is used.
	for _, v := range views {
		for _, f := range v.Files {
			s.registerAttachment(f.ID, f.Path, f.MIME)
		}
	}
	return views
}

// SendText writes a text message to the log.
func (s *Service) SendText(text string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.SendText(text, nil)
}

// SendImage sends an image file to the log.
func (s *Service) SendImage(path string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.SendImage(path)
}

// SendFile sends a file to the log.
func (s *Service) SendFile(path string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.SendFile(path)
}

// SendImageDataUrl sends an image the frontend read from a paste or drop.
func (s *Service) SendImageDataUrl(dataURL string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	path, err := a.SaveImageDataUrl(dataURL)
	if err != nil {
		return err
	}
	return a.SendImage(path)
}

// SendFileDataUrl sends a file the frontend read from a drop or a picker.
func (s *Service) SendFileDataUrl(name, dataURL string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	path, err := a.SaveFileDataUrl(name, dataURL)
	if err != nil {
		return err
	}
	return a.SendFile(path)
}

// DeleteRecord removes a record from the log.
func (s *Service) DeleteRecord(id string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	rid, ok := parseRecordID(id)
	if !ok {
		return fmt.Errorf("记录编号不对")
	}
	return a.DeleteRecord(rid)
}

// Capacity reports what the log costs on disk.
func (s *Service) Capacity() *app.Capacity {
	a := s.app
	if a == nil {
		return &app.Capacity{}
	}
	c, err := a.Capacity()
	if err != nil {
		return &app.Capacity{}
	}
	return c
}

// CollectOrphans frees the attachments that no record refers to.
func (s *Service) CollectOrphans() (int, int64, error) {
	a := s.app
	if a == nil {
		return 0, 0, fmt.Errorf("应用尚未就绪")
	}
	return a.CollectOrphans()
}

// CopyText puts text on the system clipboard.
func (s *Service) CopyText(text string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.CopyTextToClipboard(text)
}

// CopyFile puts a file's image on the system clipboard.
func (s *Service) CopyFile(path string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.CopyFileToClipboard(path)
}

// RevealFile shows a file in the system file manager.
func (s *Service) RevealFile(path string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.OpenPath(path)
}

// SetAutoCopy turns automatic clipboard copying on or off.
func (s *Service) SetAutoCopy(enabled bool) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.SetAutoCopyEnabled(enabled)
}

// SetName changes this node's display name.
func (s *Service) SetName(name string) {
	a := s.app
	if a == nil {
		return
	}
	a.SetName(name)
}

// GenerateInvite creates a new shared secret and returns its invite code.
func (s *Service) GenerateInvite() (string, error) {
	a := s.app
	if a == nil {
		return "", fmt.Errorf("应用尚未就绪")
	}
	return a.GenerateInviteCode()
}

// SetInvite adopts a shared secret from an invite code.
func (s *Service) SetInvite(code string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.SetInviteCode(code)
}

// ConnectTo dials a node at an address the user typed.
//
// The fallback when mDNS is blocked.
func (s *Service) ConnectTo(address string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.ConnectTo(address)
}

// ConnectToPair asks a node at an address for its invite code.
func (s *Service) ConnectToPair(address string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.ConnectToPair(address)
}

// ForgetPeer removes a peer from the list.
func (s *Service) ForgetPeer(peerID string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.ForgetPeer(peerID)
}

// PairWith asks a discovered node to hand over its invite code.
//
// It is what a node with no secret uses to join the log: it cannot connect,
// but it can ask.
func (s *Service) PairWith(peerID string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.PairWith(peerID)
}

// SetTheme records the theme the user picked and returns the colour the
// native window should be painted with.
func (s *Service) SetTheme(theme string) (string, error) {
	s.mu.Lock()
	s.theme = theme
	s.mu.Unlock()

	colour := themeBackground(theme)
	return fmt.Sprintf("#%02x%02x%02x", colour.Red, colour.Green, colour.Blue), nil
}

// Theme returns the theme the user picked.
func (s *Service) Theme() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.theme
}

// ApprovePeer answers an inbound connection request.
func (s *Service) ApprovePeer(peerID string, allow bool) {
	a := s.app
	if a == nil {
		return
	}
	a.ResolveApproval(peerID, allow)
}

// PumpEvents forwards business events to the frontend until ctx is done.
func (s *Service) PumpEvents(ctx context.Context) {
	a := s.app
	if a == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-a.Events():
			s.emit("lanmsg:event", ev)
		}
	}
}

// parseRecordID reads a record id written as "origin:seq".
func parseRecordID(s string) (record.ID, bool) {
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
