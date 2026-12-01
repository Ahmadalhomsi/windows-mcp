// Package buildinfo holds values injected at build time via -ldflags.
//
//	go build -ldflags "-X winmcp/internal/buildinfo.Version=1.2.3 -X winmcp/internal/buildinfo.Commit=abc123"
package buildinfo

import (
	"fmt"
	"runtime"
)

var (
	// Version is the semantic version (from the VERSION file).
	Version = "0.0.0-dev"
	// Commit is the short git commit hash.
	Commit = "unknown"
	// Date is the UTC build timestamp (RFC 3339).
	Date = "unknown"
	// DefaultToken is an optional fleet-wide access token baked into the binary.
	// Empty means every installation generates its own random token.
	DefaultToken = ""
)

const (
	ProductName = "WinMCP Agent"
	ShortName   = "winmcp-agent"
)

// String returns a human readable version line.
func String() string {
	return fmt.Sprintf("%s %s (commit %s, built %s, %s/%s)",
		ProductName, Version, Commit, Date, runtime.GOOS, runtime.GOARCH)
}
