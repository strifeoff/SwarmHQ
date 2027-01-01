package devloop

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNodeSelectionWithoutPath(t *testing.T) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		t.Skip()
	}
	home := t.TempDir()
	t.Setenv("APPDATA", home)
	t.Setenv("PATH", "")
	dir := filepath.Join(home, "local node")
	for _, file := range []string{"node.exe", "node_modules/npm/bin/npm-cli.js"} {
		p := filepath.Join(dir, file)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := ConfigureNode(t.Context(), dir, false); e != nil {
		t.Fatal(e)
	}
	if got := Inspect(); got.Node != filepath.Join(dir, "node.exe") || got.Npm == "" || os.Getenv("PATH") != "" {
		t.Fatal(got)
	}
}

func TestRuntimeArchiveConfinement(t *testing.T) {
	for _, p := range []string{"node.exe", "../outside", "C:/outside", "/root", "dir\\outside"} {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		f, _ := w.Create("node/" + p)
		f.Write([]byte("test"))
		w.Close()
		if e := extractNode(b.Bytes(), "node/", t.TempDir()); (e == nil) != (p == "node.exe") {
			t.Fatal(p, e)
		}
	}
}
