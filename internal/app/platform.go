package app

import (
	"fmt"
	"os/exec"
	"runtime"
)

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
