package main

import (
	"os/exec"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// windowBackground returns the colour to paint the native window with.
//
// The webview paints over this, but it is what shows before the first frame
// and while the system appearance changes. Matching the theme avoids a flash
// of the wrong colour.
//
// The values match the CSS: #f6f7f9 in light mode, #16181d in dark.
func windowBackground() application.RGBA {
	if systemIsDark() {
		return application.NewRGBA(0x16, 0x18, 0x1d, 0xff)
	}
	return application.NewRGBA(0xf6, 0xf7, 0xf9, 0xff)
}

// themeBackground returns the colour for an explicit theme choice.
func themeBackground(theme string) application.RGBA {
	switch theme {
	case "dark":
		return application.NewRGBA(0x16, 0x18, 0x1d, 0xff)
	case "light":
		return application.NewRGBA(0xf6, 0xf7, 0xf9, 0xff)
	default:
		return windowBackground()
	}
}

// systemIsDark reports whether the system is in dark mode.
func systemIsDark() bool {
	switch runtime.GOOS {
	case "darwin":
		return macIsDark()
	case "windows":
		return windowsIsDark()
	default:
		return false
	}
}

// macIsDark reads the macOS appearance.
func macIsDark() bool {
	out, err := exec.Command("/usr/sbin/defaults", "read", "-g", "AppleInterfaceStyle").Output()
	if err != nil {
		// The key only exists in dark mode.
		return false
	}
	return strings.TrimSpace(string(out)) == "Dark"
}

// windowsIsDark reads the Windows app theme.
//
// The registry key holds the system apps' theme: 0 is light, 1 is dark.
// Apps are expected to follow it unless the user says otherwise.
func windowsIsDark() bool {
	out, err := exec.Command("reg", "query",
		`HKCU\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`,
		"/v", "AppsUseLightTheme").Output()
	if err != nil {
		return false
	}
	// The output holds "AppsUseLightTheme    REG_DWORD    0x0".
	fields := strings.Fields(string(out))
	for i, f := range fields {
		if f == "0x0" && i > 0 {
			return false
		}
		if f == "0x1" && i > 0 {
			return true
		}
	}
	return false
}
