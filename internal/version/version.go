// Package version holds the build-time version string for the knight
// binary, overridden via -ldflags at build time (see Makefile).
package version

// Version is the knight release version. Overridden at build time with:
//
//	-ldflags "-X github.com/prnsh/knight/internal/version.Version=…"
var Version = "0.1.0-dev"
