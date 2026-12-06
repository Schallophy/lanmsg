// Package clip wraps the system clipboard.
//
// lanmsg only needs plain text and images on the clipboard. Rich text is
// deliberately not handled: a pasted bug report keeps its words but loses
// its styling, which is what the tool actually needs.
package clip

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.design/x/clipboard"
)

// Init prepares the clipboard backend. It must be called once at startup.
func Init() error {
	if err := clipboard.Init(); err != nil {
		return fmt.Errorf("clip: init: %w", err)
	}
	return nil
}

// WriteText puts text on the clipboard.
func WriteText(ctx context.Context, text string) error {
	if _, err := clipboard.Write(ctx, clipboard.FmtText, []byte(text)); err != nil {
		return fmt.Errorf("clip: write text: %w", err)
	}
	return nil
}

// WriteImage puts an image file on the clipboard.
func WriteImage(ctx context.Context, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("clip: read image: %w", err)
	}
	return WriteImageBytes(ctx, data)
}

// WriteImageBytes puts raw image bytes on the clipboard.
func WriteImageBytes(ctx context.Context, data []byte) error {
	if _, err := clipboard.Write(ctx, clipboard.FmtImage, data); err != nil {
		return fmt.Errorf("clip: write image: %w", err)
	}
	return nil
}

// ImageFormatFor guesses an image format from a file name.
func ImageFormatFor(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "png"
	case ".jpg", ".jpeg":
		return "jpeg"
	case ".gif":
		return "gif"
	case ".webp":
		return "webp"
	default:
		return "png"
	}
}

// MimeForImage maps an image format to its MIME type.
func MimeForImage(format string) string {
	switch format {
	case "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	default:
		return "image/png"
	}
}
