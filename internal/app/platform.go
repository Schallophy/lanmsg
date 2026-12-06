package app

import (
	"fmt"
	"os/exec"
	"runtime"
)

// hostPlatform returns a short platform label.
func hostPlatform() string { return runtime.GOOS }

// openPath reveals a file in the system file manager.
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
