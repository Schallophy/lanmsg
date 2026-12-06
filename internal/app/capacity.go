package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"lanmsg/internal/store"
)

// Capacity is what the log costs on disk.
//
// It is what the capacity view shows, so the user can see where the space
// went and what a deletion left behind.
type Capacity struct {
	// TotalBytes is everything: the database and the attachment bytes.
	TotalBytes int64 `json:"totalBytes"`
	// RecordBytes is the size of the database.
	RecordBytes int64 `json:"recordBytes"`
	// AttachmentBytes is the size of the attachment files.
	AttachmentBytes int64 `json:"attachmentBytes"`
	// OrphanBytes is what deletions left behind, and can be freed.
	OrphanBytes int64 `json:"orphanBytes"`
	// Records is how many records the log holds.
	Records int `json:"records"`
	// Tombstones is how many of them are tombstones.
	Tombstones int `json:"tombstones"`
	// Attachments is how many attachments are stored.
	Attachments int `json:"attachments"`
	// Orphans is how many attachments nothing refers to.
	Orphans int `json:"orphans"`
}

// Capacity reports what the log costs.
func (a *App) Capacity() (*Capacity, error) {
	ctx := a.ctx
	out := &Capacity{}

	// The database file.
	dbPath := filepath.Join(a.store.Root(), "lanmsg.db")
	if info, err := os.Stat(dbPath); err == nil {
		out.RecordBytes = info.Size()
	}

	// The attachment bytes.
	dir := a.store.AttachmentsDir()
	var total int64
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		total += info.Size()
		return nil
	})
	out.AttachmentBytes = total

	// What is in the log.
	records, err := a.store.Records(ctx, 100000)
	if err != nil {
		return nil, err
	}
	out.Records = len(records)
	for _, rec := range records {
		if rec.Kind == "delete" || rec.Kind == "restore" {
			out.Tombstones++
		}
	}

	// The attachments and the orphans.
	orphans, err := a.store.OrphanedAttachments(ctx)
	if err != nil {
		return nil, err
	}
	out.Orphans = len(orphans)
	for _, o := range orphans {
		out.OrphanBytes += o.Size
	}
	out.Attachments = out.Orphans
	for _, rec := range records {
		atts, err := a.store.Attachments(ctx, rec.ID)
		if err != nil {
			continue
		}
		out.Attachments += len(atts)
	}

	out.TotalBytes = out.RecordBytes + out.AttachmentBytes
	return out, nil
}

// CollectOrphans frees the attachments that no record refers to.
//
// It returns how many were freed and how many bytes that was.
func (a *App) CollectOrphans() (int, int64, error) {
	count, freed, err := a.store.CollectOrphans(a.ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("app: 清理附件: %w", err)
	}
	return count, freed, nil
}

// attachmentCount is a helper for the capacity view.
func (a *App) attachmentCount(ctx context.Context) int {
	records, err := a.store.Records(ctx, 100000)
	if err != nil {
		return 0
	}
	n := 0
	for _, rec := range records {
		atts, err := a.store.Attachments(ctx, rec.ID)
		if err != nil {
			continue
		}
		n += len(atts)
	}
	return n
}

var _ = store.ErrNotFound
