// Package buildinfo carries the version the binary was built with.
//
// The value is set at link time, so a released binary can say which
// release it is without reading anything from disk:
//
//	go build -ldflags "-X lanmsg/internal/buildinfo.Version=v0.1.0"
package buildinfo

// Version is the release this binary came from.
//
// It is "dev" for a local build. CI sets it from the git tag.
var Version = "dev"

// Commit is the git revision the binary was built from, set the same way.
var Commit = ""

// String renders the version for display.
func String() string {
	if Commit == "" {
		return Version
	}
	short := Commit
	if len(short) > 7 {
		short = short[:7]
	}
	return Version + " (" + short + ")"
}
