package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopHelperConfig(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "user's GitHub Desktop.app", "git-credential-manager")
	if err := os.MkdirAll(filepath.Dir(helper), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n[ \"$1\" = get ] || exit 1\ncat >/dev/null\nprintf 'username=test\\npassword=fixture\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"github.com", "example.org"} {
		cmd := exec.CommandContext(t.Context(), "/usr/bin/git", "-c", desktopHelperConfig(helper), "credential", "fill")
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "PATH=/usr/bin:/bin"}
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
		out, err := cmd.Output()
		if host == "github.com" {
			if err != nil || !strings.Contains(string(out), "password=fixture") {
				t.Fatal("Git did not invoke bundled helper", err)
			}
		} else if err == nil || len(out) > 0 {
			t.Fatal("unexpected helper for unrelated host")
		}
	}
}

func TestDesktopManagerRejectsUnsignedHelper(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	helper := filepath.Join(home, "Applications/GitHub Desktop.app/Contents/Resources/app/git/libexec/git-core/git-credential-manager")
	if err := os.MkdirAll(filepath.Dir(helper), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if desktopManager(t.Context()) == helper {
		t.Fatal("accepted unsigned app")
	}
}
