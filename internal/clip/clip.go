// Package clip wraps the system clipboard.
//
// lanmsg only needs plain text and images on the clipboard. Rich text is
// deliberately not handled: a pasted bug report keeps its words but loses
// its styling, which is what the tool actually needs.
package clip

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	"golang.design/x/clipboard"
)

// ErrNoData means the clipboard holds nothing in the requested format.
var ErrNoData = clipboard.ErrNoData

// Init prepares the clipboard backend. It must be called once at startup.
func Init() error {
	if err := clipboard.Init(); err != nil {
		return fmt.Errorf("clip: init: %w", err)
	}
	return nil
}

// ReadText returns the clipboard's plain text content.
//
// It returns an empty string when the clipboard holds no text.
func ReadText(ctx context.Context) (string, error) {
	data, err := clipboard.Read(ctx, clipboard.FmtText)
	if errors.Is(err, clipboard.ErrNoData) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("clip: read text: %w", err)
	}
	return string(data), nil
}

// WriteText puts text on the clipboard.
func WriteText(ctx context.Context, text string) error {
	if _, err := clipboard.Write(ctx, clipboard.FmtText, []byte(text)); err != nil {
		return fmt.Errorf("clip: write text: %w", err)
	}
	return nil
}

// ReadImage returns the clipboard's image content, if any.
//
// It returns nil when the clipboard holds no image.
func ReadImage(ctx context.Context) (image.Image, error) {
	data, err := clipboard.Read(ctx, clipboard.FmtImage)
	if errors.Is(err, clipboard.ErrNoData) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("clip: read image: %w", err)
	}
	if len(data) == 0 {
		return nil, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("clip: decode image: %w", err)
	}
	return img, nil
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
