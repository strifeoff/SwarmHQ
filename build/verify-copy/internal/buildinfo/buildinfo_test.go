package buildinfo

import "testing"

// TestBanner checks the start line, including the empty stamp of a test build.
func TestBanner(t *testing.T) {
	if got := Banner("0.1.0", "abc1234", "dev"); got != "Agentum 0.1.0 (abc1234) | контур: dev" {
		t.Errorf("Banner() = %q", got)
	}
	// A build without the stamping must not fall apart.
	if got := Banner("", "", ""); got != "Agentum dev (none) | контур: stable" {
		t.Errorf("Banner(empty) = %q", got)
	}
	if got := Banner("  ", "x", ""); got != "Agentum dev (x) | контур: stable" {
		t.Errorf("Banner(blanks) = %q", got)
	}
}
