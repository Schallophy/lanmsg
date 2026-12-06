package app

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lanmsg/internal/clip"
	"lanmsg/internal/protocol"
	"lanmsg/internal/store"
	"lanmsg/internal/transport"
)

// SendText sends a plain-text message to a peer.
//
// Images that were pasted into the input box are referenced by an image
// token; their bytes travel as separate image frames and are attached to the
// same message on the receiving side.
func (a *App) SendText(peerID, text string) error {
	sess, err := a.session(peerID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}

	payload, err := protocol.MarshalJSON(protocol.TextPayload{Text: text})
	if err != nil {
		return err
	}
	if err := sess.Write(protocol.Frame{Type: protocol.TypeText, Payload: payload}); err != nil {
		return fmt.Errorf("app: send text: %w", err)
	}

	now := time.Now()
	msg := store.Message{
		ID:        transport.RandomID(),
		PeerID:    peerID,
		Direction: store.DirectionOut,
		Kind:      store.KindText,
		Body:      text,
		SentAt:    now.UnixMilli(),
		CreatedAt: now.UnixMilli(),
	}
	a.store.SaveMessage(a.ctx, msg)
	view := messageToView(msg)
	a.emit(Event{Type: EventMessage, PeerID: peerID, Message: &view})
	return nil
}

// MaxInlineImageSize is the largest image that may travel as an inline image.
//
// Inline images travel as a single frame, so they must fit in one protocol
// payload. The bytes are base64 encoded in JSON, which adds about a third.
const MaxInlineImageSize = 4 << 20 // 4 MiB

// SendImage sends an image file to a peer as an inline image.
func (a *App) SendImage(peerID, path string) error {
	sess, err := a.session(peerID)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("app: read image: %w", err)
	}
	// Base64 grows the payload by about a third, and the result must still
	// fit in one protocol frame.
	if len(data) > MaxInlineImageSize {
		return fmt.Errorf("app: 图片超过 %d MB，请用文件方式发送", MaxInlineImageSize>>20)
	}

	id := transport.RandomID()
	name := filepath.Base(path)
	mime := clip.MimeForImage(clip.ImageFormatFor(path))
	payload, err := protocol.MarshalJSON(protocol.ImagePayload{
		ID:   id,
		Name: name,
		MIME: mime,
		Data: data,
	})
	if err != nil {
		return err
	}
	if err := sess.Write(protocol.Frame{Type: protocol.TypeImage, Payload: payload}); err != nil {
		return fmt.Errorf("app: send image: %w", err)
	}

	now := time.Now()
	msg := store.Message{
		ID:        transport.RandomID(),
		PeerID:    peerID,
		Direction: store.DirectionOut,
		Kind:      store.KindText,
		Body:      protocol.ImageToken(id),
		SentAt:    now.UnixMilli(),
		CreatedAt: now.UnixMilli(),
		Files: []store.Attachment{{
			ID:        id,
			Name:      name,
			MIME:      mime,
			Size:      int64(len(data)),
			CreatedAt: now.UnixMilli(),
		}},
	}
	a.store.SaveMessage(a.ctx, msg)
	view := messageToView(msg)
	a.emit(Event{Type: EventMessage, PeerID: peerID, Message: &view})
	return nil
}

// SendFile sends a file to a peer as its own message.
func (a *App) SendFile(peerID, path string) error {
	sess, err := a.session(peerID)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("app: stat file: %w", err)
	}
	if info.Size() > MaxFileSize {
		return fmt.Errorf("app: 文件超过 %d MB 上限", MaxFileSize>>20)
	}

	id := transport.RandomID()
	name := filepath.Base(path)
	meta := protocol.FileMeta{
		ID:   id,
		Name: name,
		MIME: mimeForFile(name),
		Size: info.Size(),
	}
	payload, err := protocol.MarshalJSON(meta)
	if err != nil {
		return err
	}
	if err := sess.Write(protocol.Frame{Type: protocol.TypeFileMeta, Payload: payload}); err != nil {
		return fmt.Errorf("app: send file: %w", err)
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("app: open file: %w", err)
	}
	defer f.Close()

	const chunkSize = 512 << 10
	buf := make([]byte, chunkSize)
	var offset int64
	for {
		n, err := f.Read(buf)
		if n > 0 {
			chunk, err := protocol.MarshalJSON(protocol.FileChunk{
				ID:     id,
				Offset: offset,
				Data:   buf[:n],
			})
			if err != nil {
				return err
			}
			if err := sess.Write(protocol.Frame{Type: protocol.TypeFileChunk, Payload: chunk}); err != nil {
				return fmt.Errorf("app: send file chunk: %w", err)
			}
			offset += int64(n)
		}
		if err != nil {
			break
		}
	}

	end, err := protocol.MarshalJSON(protocol.FileEnd{ID: id})
	if err != nil {
		return err
	}
	if err := sess.Write(protocol.Frame{Type: protocol.TypeFileEnd, Payload: end}); err != nil {
		return fmt.Errorf("app: send file end: %w", err)
	}

	now := time.Now()
	msg := store.Message{
		ID:        transport.RandomID(),
		PeerID:    peerID,
		Direction: store.DirectionOut,
		Kind:      store.KindFile,
		Body:      name,
		SentAt:    now.UnixMilli(),
		CreatedAt: now.UnixMilli(),
		Files: []store.Attachment{{
			ID:        id,
			Name:      name,
			MIME:      meta.MIME,
			Size:      info.Size(),
			CreatedAt: now.UnixMilli(),
		}},
	}
	a.store.SaveMessage(a.ctx, msg)
	view := messageToView(msg)
	a.emit(Event{Type: EventMessage, PeerID: peerID, Message: &view})
	return nil
}

// mimeForFile guesses a MIME type from a file name.
func mimeForFile(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt", ".log", ".md":
		return "text/plain"
	case ".json":
		return "application/json"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	case ".zip":
		return "application/zip"
	default:
		return "application/octet-stream"
	}
}

// session returns the live session for a peer.
func (a *App) session(peerID string) (*transport.Session, error) {
	a.mu.RLock()
	sess, ok := a.sessions[peerID]
	a.mu.RUnlock()
	if !ok {
		return nil, ErrNotConnected
	}
	return sess, nil
}

// Peers returns the GUI view of every known peer.
func (a *App) Peers() []PeerView {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]PeerView, 0, len(a.peers))
	for _, st := range a.peers {
		out = append(out, st.view)
	}
	return out
}

// Messages returns the conversation with a peer.
func (a *App) Messages(peerID string, limit int) ([]MessageView, error) {
	msgs, err := a.store.ListMessages(a.ctx, peerID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]MessageView, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, messageToView(m))
	}
	return out, nil
}

// ClipboardText returns the clipboard's plain text.
func (a *App) ClipboardText() (string, error) {
	return clip.ReadText(a.ctx)
}

// ClipboardImagePath copies the clipboard's image into the store and returns
// its path, so that it can be sent as an inline image.
//
// It returns an empty path when the clipboard holds no image.
func (a *App) ClipboardImagePath() (string, error) {
	data, err := clip.ReadImage(a.ctx)
	if err != nil {
		return "", err
	}
	if data == nil {
		return "", nil
	}
	now := time.Now()
	path, err := a.store.AttachmentPath("clipboard", "clipboard.png", now)
	if err != nil {
		return "", err
	}
	if _, err := store.WriteAttachment(path, encodePNG(data)); err != nil {
		return "", err
	}
	return path, nil
}

// SaveImageDataUrl stores an image the frontend sent as a data URL and
// returns its path on disk.
//
// The frontend reads pasted and dropped images as data URLs because the
// webview cannot hand over a file path directly.
func (a *App) SaveImageDataUrl(dataURL string) (string, error) {
	const prefix = "data:image/"
	if !strings.HasPrefix(dataURL, prefix) {
		return "", fmt.Errorf("app: 不是图片数据")
	}
	rest := dataURL[len(prefix):]
	comma := strings.Index(rest, ",")
	if comma < 0 {
		return "", fmt.Errorf("app: 图片数据格式错误")
	}
	meta := rest[:comma]
	payload := rest[comma+1:]

	var data []byte
	var err error
	if strings.HasSuffix(meta, ";base64") {
		data, err = base64.StdEncoding.DecodeString(payload)
	} else {
		var decoded string
		decoded, err = url.QueryUnescape(payload)
		data = []byte(decoded)
	}
	if err != nil {
		return "", fmt.Errorf("app: 图片数据解码失败: %w", err)
	}

	ext := ".png"
	switch {
	case strings.Contains(meta, "jpeg"):
		ext = ".jpg"
	case strings.Contains(meta, "gif"):
		ext = ".gif"
	case strings.Contains(meta, "webp"):
		ext = ".webp"
	}

	path, err := a.store.AttachmentPath("outgoing", "image"+ext, time.Now())
	if err != nil {
		return "", err
	}
	if _, err := store.WriteAttachment(path, data); err != nil {
		return "", err
	}
	return path, nil
}

// Attachment describes a stored attachment.
type Attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	MIME string `json:"mime"`
	Size int64  `json:"size"`
	Path string `json:"path"`
}

// Attachments returns the attachments of the conversation with a peer.
//
// The frontend uses this to display received images and to offer the files
// for opening in the file manager.
func (a *App) Attachments(peerID string) []Attachment {
	msgs, err := a.store.ListMessages(a.ctx, peerID, 500)
	if err != nil {
		return nil
	}
	var out []Attachment
	for _, m := range msgs {
		for _, f := range m.Files {
			out = append(out, Attachment{
				ID:   f.ID,
				Name: f.Name,
				MIME: f.MIME,
				Size: f.Size,
				Path: f.Path,
			})
		}
	}
	return out
}

// CopyTextToClipboard puts text on the system clipboard.
func (a *App) CopyTextToClipboard(text string) error {
	return clip.WriteText(a.ctx, text)
}

// CopyFileToClipboard puts a file's image on the system clipboard.
func (a *App) CopyFileToClipboard(path string) error {
	return clip.WriteImage(a.ctx, path)
}

// OpenPath reveals a file in the system file manager.
func (a *App) OpenPath(path string) error {
	return openPath(path)
}
