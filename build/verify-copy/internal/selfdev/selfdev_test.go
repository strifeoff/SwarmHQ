package selfdev

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCheckCoversTheGuardRules walks every refusal and bypass of the guard.
func TestCheck(t *testing.T) {
	// A specification without self_dev runs freely.
	if err := Check(false, true, false, ""); err != nil {
		t.Errorf("a plain specification was refused: %v", err)
	}

	// The -yes flag is refused with an explanation, in every workspace.
	err := Check(true, true, true, "")
	if !errors.Is(err, ErrYes) || !strings.Contains(err.Error(), "-yes") {
		t.Errorf("Check(self_dev, -yes) = %v, want the -yes refusal", err)
	}

	// A workspace without .git is refused, with the git init hint.
	empty := t.TempDir()
	err = Check(true, false, false, empty)
	if err == nil || !strings.Contains(err.Error(), "git init") {
		t.Errorf("Check(no .git) = %v, want the git init hint", err)
	}

	// A git repository passes.
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Check(true, false, false, repo); err != nil {
		t.Errorf("Check(git repo) = %v", err)
	}

	// The -no-git-check bypass lets a workspace without .git run, for tests.
	if err := Check(true, false, true, empty); err != nil {
		t.Errorf("-no-git-check did not bypass the .git check: %v", err)
	}
}
