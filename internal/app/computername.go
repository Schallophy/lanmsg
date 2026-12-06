package app

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// computerName returns the name the user gave this machine.
//
// On macOS this is the computer name from System Settings, which may hold
// non-ASCII characters. The hostname is not the same thing: macOS rewrites
// non-ASCII letters into pinyin there so that the name works for mDNS.
//
// On Windows the computer name is read from the environment.
func computerName() string {
	switch runtime.GOOS {
	case "darwin":
		return macComputerName()
	case "windows":
		return strings.TrimSpace(os.Getenv("COMPUTERNAME"))
	default:
		return ""
	}
}

// macComputerName reads the macOS computer name.
func macComputerName() string {
	out, err := exec.Command("/usr/sbin/scutil", "--get", "ComputerName").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
