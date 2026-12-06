package main

import (
	"context"
	"fmt"
	"sync"

	"lanmsg/internal/app"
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
	// theme is the appearance the user picked: "system", "light" or "dark".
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

// SetEventSink installs the callback used to push events to the frontend.
func (s *Service) SetEventSink(fn func(name string, data any)) {
	s.mu.Lock()
	s.onEvent = fn
	s.mu.Unlock()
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
	NodeID      string `json:"nodeId"`
	NodeName    string `json:"nodeName"`
	Fingerprint string `json:"fingerprint"`
	HasSecret   bool   `json:"hasSecret"`
	InviteCode  string `json:"inviteCode"`
	AutoCopy    bool   `json:"autoCopy"`
	Port        int    `json:"port"`
}

// Status returns the current status summary.
func (s *Service) Status() Status {
	a := s.app
	if a == nil {
		return Status{}
	}
	id, name := a.Identity()
	return Status{
		NodeID:      id,
		NodeName:    name,
		Fingerprint: a.Fingerprint(),
		HasSecret:   a.HasSecret(),
		InviteCode:  a.InviteCode(),
		AutoCopy:    a.AutoCopyEnabled(),
		Port:        a.Port(),
	}
}

// Peers returns the known peers.
func (s *Service) Peers() []app.PeerView {
	a := s.app
	if a == nil {
		return nil
	}
	return a.Peers()
}

// Messages returns the conversation with a peer.
func (s *Service) Messages(peerID string, limit int) []app.MessageView {
	a := s.app
	if a == nil {
		return nil
	}
	msgs, err := a.Messages(peerID, limit)
	if err != nil {
		return nil
	}
	// The history may hold attachments the webview has not seen yet.
	for _, m := range msgs {
		for _, f := range m.Files {
			s.registerAttachment(f.ID, f.Path, f.MIME)
		}
	}
	return msgs
}

// Attachments returns the attachments of the conversation with a peer.
func (s *Service) Attachments(peerID string) []app.Attachment {
	a := s.app
	if a == nil {
		return nil
	}
	return a.Attachments(peerID)
}

// SendText sends a text message to a peer.
func (s *Service) SendText(peerID, text string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.SendText(peerID, text)
}

// SendImage sends an image file to a peer as an inline image.
func (s *Service) SendImage(peerID, path string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.SendImage(peerID, path)
}

// SendFile sends a file to a peer as its own message.
func (s *Service) SendFile(peerID, path string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	return a.SendFile(peerID, path)
}

// SendImageDataUrl sends an image the frontend read from a paste or drop.
func (s *Service) SendImageDataUrl(peerID, dataURL string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	path, err := a.SaveImageDataUrl(dataURL)
	if err != nil {
		return err
	}
	return a.SendImage(peerID, path)
}

// SendFileDataUrl sends a file the frontend read from a drop or a picker.
func (s *Service) SendFileDataUrl(peerID, name, dataURL string) error {
	a := s.app
	if a == nil {
		return fmt.Errorf("应用尚未就绪")
	}
	path, err := a.SaveFileDataUrl(name, dataURL)
	if err != nil {
		return err
	}
	return a.SendFile(peerID, path)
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

// SetTheme records the theme the user picked and returns the colour the
// native window should be painted with.
//
// The webview paints over the window, but the window shows before the first
// frame and while the theme changes.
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
