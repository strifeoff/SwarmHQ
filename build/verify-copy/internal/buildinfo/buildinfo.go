// Package buildinfo formats the version line every program prints at start.
// The version and the commit are stamped into the binaries at build time by
// scripts/compile.sh; a binary built without the stamping keeps the defaults,
// so an empty stamp never breaks the line.
package buildinfo

import (
	"fmt"
	"strings"
)

// The values a run reports when it was built without the stamping.
const (
	// DefaultVersion names an unstamped build.
	DefaultVersion = "dev"
	// DefaultCommit names a build without a known commit.
	DefaultCommit = "none"
	// DefaultContour is the contour a run belongs to when none is named.
	DefaultContour = "stable"
)

// Banner renders the start line "Agentum <версия> (<коммит>) | контур: <имя>".
// Empty values fall back to the defaults, so a test build prints a sane line.
func Banner(version, commit, contour string) string {
	if strings.TrimSpace(version) == "" {
		version = DefaultVersion
	}
	if strings.TrimSpace(commit) == "" {
		commit = DefaultCommit
	}
	if strings.TrimSpace(contour) == "" {
		contour = DefaultContour
	}
	return fmt.Sprintf("Agentum %s (%s) | контур: %s", version, commit, contour)
}
