package app

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os/exec"
	"runtime"
)

// encodePNG encodes an image as PNG bytes.
func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

// openPath reveals a file or opens it with the system default handler.
func openPath(path string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", "-R", path).Start()
	case "windows":
		return exec.Command("explorer", "/select,", path).Start()
	default:
		return fmt.Errorf("app: unsupported platform %s", runtime.GOOS)
	}
}
