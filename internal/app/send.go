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
	"lanmsg/internal/record"
	"lanmsg/internal/store"
)

// MaxTextSize is the largest text message that may be written.
const MaxTextSize = 256 << 10

// MaxFileSize is the largest file that may be written.
const MaxFileSize = 200 << 20

// SendText writes a text message to the log.
//
// It goes to every node, not to one peer: the log has no private
// conversations.
func (a *App) SendText(text string, replyTo *record.ID) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if len(text) > MaxTextSize {
		return fmt.Errorf("app: 消息超过 %d KB 上限", MaxTextSize>>10)
	}
	if a.log == nil {
		return fmt.Errorf("app: 日志尚未就绪")
	}

	rec, err := a.log.Write(a.ctx, record.KindText, []byte(text), replyTo, nil)
	if err != nil {
		return err
	}
	a.afterWrite(rec)
	return nil
}

// SendImage writes a message with an image into the log.
func (a *App) SendImage(path string) error {
	if a.log == nil {
		return fmt.Errorf("app: 日志尚未就绪")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("app: read image: %w", err)
	}
	// Base64 grows the payload by about a third.
	if len(data) > 4<<20 {
		return fmt.Errorf("app: 图片超过 4 MB")
	}

	att := record.Attachment{
		Hash: record.HashOf(data),
		Name: filepath.Base(path),
		MIME: clip.MimeForImage(clip.ImageFormatFor(path)),
		Size: int64(len(data)),
	}

	// The record is written first, then the bytes are attached to it.
	rec, err := a.log.Write(a.ctx, record.KindImage, []byte(""), nil, nil)
	if err != nil {
		return err
	}
	if err := a.store.PutAttachment(a.ctx, rec, att, data); err != nil {
		return err
	}
	a.afterWrite(rec)
	return nil
}

// SendFile writes a file into the log as its own record.
func (a *App) SendFile(path string) error {
	if a.log == nil {
		return fmt.Errorf("app: 日志尚未就绪")
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("app: stat file: %w", err)
	}
	if info.Size() > MaxFileSize {
		return fmt.Errorf("app: 文件超过 %d MB 上限", MaxFileSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("app: read file: %w", err)
	}

	att := record.Attachment{
		Hash: record.HashOf(data),
		Name: filepath.Base(path),
		MIME: mimeForFile(filepath.Base(path)),
		Size: info.Size(),
	}

	rec, err := a.log.Write(a.ctx, record.KindFile, []byte(att.Name), nil, nil)
	if err != nil {
		return err
	}
	if err := a.store.PutAttachment(a.ctx, rec, att, data); err != nil {
		return err
	}
	a.afterWrite(rec)
	return nil
}

// DeleteRecord removes a record from the log and leaves a tombstone.
//
// Only the node that wrote a record may delete it.
func (a *App) DeleteRecord(id record.ID) error {
	if a.log == nil {
		return fmt.Errorf("app: 日志尚未就绪")
	}
	if id.Origin != a.nodeID() {
		return fmt.Errorf("app: 只能删除自己写的记录")
	}
	// A second delete of the same record would only add a tombstone that
	// says what the first one already said.
	deleted, err := a.store.IsDeleted(a.ctx, id)
	if err != nil {
		return err
	}
	if deleted {
		return nil
	}
	if err := a.log.Delete(a.ctx, record.Target{
		Origin: id.Origin,
		From:   id.Seq,
		To:     id.Seq,
	}); err != nil {
		return err
	}
	// The tombstone is written a moment later, merged with any other
	// deletions made in the same breath. Tell the window now that the
	// content is gone; the tombstone itself is bookkeeping.
	a.emitDeletion(record.Target{Origin: id.Origin, From: id.Seq, To: id.Seq})
	return nil
}

// afterWrite tells the GUI about a record and pushes it to the peers.
func (a *App) afterWrite(rec record.Record) {
	a.bumpRecordCount()

	if view, err := a.viewOf(rec); err == nil {
		a.emit(Event{Type: EventMessage, PeerID: rec.ID.Origin, Message: &view})
	}
	a.pushToPeers(rec)
}

// pushToPeers sends a record to every connected peer.
//
// The record's attachments travel with it, so that an image or a file arrives
// complete rather than as a reference to bytes the peer does not have.
func (a *App) pushToPeers(rec record.Record) {
	a.pushToPeersExcept(rec, "")
}

// pushToPeersExcept sends a record to every connected peer but one.
//
// Each peer has a queue that sends one record at a time. Handing the record
// to the queue returns immediately, so writing a burst of images does not
// hold them all in memory waiting for the network.
func (a *App) pushToPeersExcept(rec record.Record, skipPeer string) {
	a.mu.RLock()
	senders := make([]*sender, 0, len(a.outbox))
	for id, s := range a.outbox {
		if id == skipPeer {
			continue
		}
		senders = append(senders, s)
	}
	a.mu.RUnlock()

	for _, s := range senders {
		s.enqueue(rec)
	}
}

// Records returns the log, oldest first.
func (a *App) Records(limit int) ([]MessageView, error) {
	if a.log == nil {
		return nil, nil
	}
	records, err := a.log.Records(a.ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]MessageView, 0, len(records))
	for _, rec := range records {
		view, err := a.viewOf(rec)
		if err != nil {
			continue
		}
		out = append(out, view)
	}
	return out, nil
}

// Peers returns the GUI view of every known peer.
func (a *App) Peers() []PeerView {
	hasSecret := a.HasSecret()
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]PeerView, 0, len(a.peers))
	for _, st := range a.peers {
		view := st.view
		// Whether a node can be paired with depends on this node having no
		// secret, which can change after the view was recorded.
		if !hasSecret && view.Fingerprint != "" && view.Status == StatusOffline {
			view.Status = StatusPairable
		}
		out = append(out, view)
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

// SaveImageDataUrl stores an image the frontend sent as a data URL and
// returns its path on disk.
//
// The webview reads pasted and dropped images as data URLs because it
// cannot hand over a file path directly.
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

	path, err := a.store.StagingPath("image" + ext)
	if err != nil {
		return "", err
	}
	if err := store.WriteStaged(path, data); err != nil {
		return "", err
	}
	return path, nil
}

// SaveFileDataUrl stores a file the frontend sent as a data URL and returns
// its path on disk.
func (a *App) SaveFileDataUrl(name, dataURL string) (string, error) {
	const prefix = "data:"
	if !strings.HasPrefix(dataURL, prefix) {
		return "", fmt.Errorf("app: 不是文件数据")
	}
	rest := dataURL[len(prefix):]
	comma := strings.Index(rest, ",")
	if comma < 0 {
		return "", fmt.Errorf("app: 文件数据格式错误")
	}
	meta := rest[:comma]
	payload := rest[comma+1:]
	if !strings.HasSuffix(meta, ";base64") {
		return "", fmt.Errorf("app: 只支持 base64 数据")
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("app: 文件数据解码失败: %w", err)
	}

	path, err := a.store.StagingPath(filepath.Base(name))
	if err != nil {
		return "", err
	}
	if err := store.WriteStaged(path, data); err != nil {
		return "", err
	}
	return path, nil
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

// nowMillis returns the current time in milliseconds.
func nowMillis() int64 { return time.Now().UnixMilli() }

// bumpRecordCount tells discovery how many records this node holds now.
//
// The count is what other nodes use to decide which log is the older one,
// so it has to follow the log as it grows, whether the growth came from
// writing here or from receiving.
func (a *App) bumpRecordCount() {
	a.mu.RLock()
	disc := a.disc
	a.mu.RUnlock()
	if disc != nil {
		disc.SetRecordCount(a.recordCount())
	}
}

// recordCount reports how many records this node holds.
//
// It decides which side keeps its key when two logs meet: the one with more
// history is the log, and the other joins it. An empty node that meets a
// populated one should not force the populated one to give up its key.
func (a *App) recordCount() int {
	if a.store == nil {
		return 0
	}
	n, err := a.store.CountRecords(a.ctx)
	if err != nil {
		return 0
	}
	return n
}
