package sshfs

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// newWorkspace builds a workspace over the fake file system. The returned dial
// counter says how many connections were opened.
func newWorkspace(fs *fakeFS) (*Workspace, *int) {
	dials := new(int)
	ws := &Workspace{cfg: Config{Timeout: 5 * time.Second}.withDefaults()}
	ws.dial = func(context.Context) (*remote, error) {
		*dials++
		return fakeRemote(testRoot, fs), nil
	}
	return ws, dials
}

func TestWorkspaceReadWriteRoundTrip(t *testing.T) {
	fs := newFakeFS()
	ws, _ := newWorkspace(fs)

	data, err := ws.ReadFile("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "privet" {
		t.Errorf("ReadFile(a.txt) = %q, want %q", data, "privet")
	}
	if err := ws.WriteFile("notes/new.txt", []byte("zametki")); err != nil {
		t.Fatal(err)
	}
	data, err = ws.ReadFile("notes/new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "zametki" {
		t.Errorf("ReadFile(notes/new.txt) = %q, want %q", data, "zametki")
	}
	if _, ok := fs.node(testRoot + "/notes"); !ok {
		t.Error("WriteFile did not create the parent directories")
	}
}

func TestWorkspaceWriteOverwrites(t *testing.T) {
	fs := newFakeFS()
	ws, _ := newWorkspace(fs)

	if err := ws.WriteFile("a.txt", []byte("novoye")); err != nil {
		t.Fatal(err)
	}
	data, err := ws.ReadFile("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "novoye" {
		t.Errorf("after a write ReadFile = %q, want %q", data, "novoye")
	}
}

func TestWorkspaceWriteRefusesWhatItMustNot(t *testing.T) {
	fs := newFakeFS()
	// A symlink inside the root is followed, like in the local workspace, but a
	// dangling one is refused so it cannot become the file it points at.
	fs.nodes[testRoot+"/link.txt"] = &fakeNode{link: "a.txt"}
	fs.nodes[testRoot+"/dangling"] = &fakeNode{link: "missing.txt"}
	ws, _ := newWorkspace(fs)

	tests := []struct {
		name string
		path string
		want string
	}{
		{"root", ".", "workspace root"},
		{"dangling symlink", "dangling", "symlink"},
		{"directory", "sub", "directory"},
		{"outside the root", "../outside.txt", "escapes"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ws.WriteFile(test.path, []byte("x"))
			if err == nil {
				t.Fatalf("WriteFile(%q) succeeded", test.path)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("WriteFile(%q) error = %q, want it to mention %q", test.path, err, test.want)
			}
		})
	}
	// A symlink whose target stays inside the root is written through.
	if err := ws.WriteFile("link.txt", []byte("changed")); err != nil {
		t.Fatal(err)
	}
	if got := string(fs.nodes[testRoot+"/a.txt"].data); got != "changed" {
		t.Errorf("writing through an in-root symlink left %q", got)
	}

}

func TestWorkspaceReadRejectsEscapes(t *testing.T) {
	fs := newFakeFS()
	fs.nodes["/etc/passwd"] = &fakeNode{data: []byte("root:x")}
	ws, _ := newWorkspace(fs)

	for _, path := range []string{"../outside.txt", "/etc/passwd", "sub/../../x"} {
		if _, err := ws.ReadFile(path); err == nil {
			t.Errorf("ReadFile(%q) succeeded outside the root", path)
		}
	}
	if _, err := ws.ReadFile("net.txt"); err == nil {
		t.Error("ReadFile accepted a file that does not exist")
	}
}

func TestWorkspaceListDir(t *testing.T) {
	fs := newFakeFS()
	ws, _ := newWorkspace(fs)

	entries, err := ws.ListDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, item := range entries {
		names = append(names, item.Name)
	}
	if strings.Join(names, ",") != "a.txt,sub" {
		t.Errorf("ListDir(.) = %v, want a.txt and sub sorted", names)
	}
	if entries[1].Path != "sub" || !entries[1].Dir {
		t.Errorf("ListDir(.) entry for sub = %+v", entries[1])
	}
	if entries[0].Path != "a.txt" || entries[0].Size != int64(len("privet")) {
		t.Errorf("ListDir(.) entry for a.txt = %+v", entries[0])
	}

	entries, err = ws.ListDir("sub")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "b.txt" || entries[0].Path != "sub/b.txt" {
		t.Errorf("ListDir(sub) = %+v", entries)
	}
	if _, err := ws.ListDir("../"); err == nil {
		t.Error("ListDir accepted a path outside the root")
	}
}

func TestWorkspaceStat(t *testing.T) {
	fs := newFakeFS()
	ws, _ := newWorkspace(fs)

	root, err := ws.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	if root.Path != "." || root.Name != "." || !root.Dir {
		t.Errorf("Stat(.) = %+v, want the root", root)
	}
	file, err := ws.Stat("sub/b.txt")
	if err != nil {
		t.Fatal(err)
	}
	if file.Path != "sub/b.txt" || file.Name != "b.txt" || file.Dir || file.Size != 2 {
		t.Errorf("Stat(sub/b.txt) = %+v", file)
	}
	if _, err := ws.Stat("net.txt"); err == nil {
		t.Error("Stat accepted a path that does not exist")
	}
}

func TestWorkspaceRemove(t *testing.T) {
	fs := newFakeFS()
	fs.nodes[testRoot+"/empty"] = &fakeNode{dir: true}
	ws, _ := newWorkspace(fs)

	if err := ws.Remove("a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, ok := fs.node(testRoot + "/a.txt"); ok {
		t.Error("Remove left the file in place")
	}
	if err := ws.Remove("empty"); err != nil {
		t.Fatal(err)
	}
	// A directory with children is not removed, and neither is the root.
	if err := ws.Remove("sub"); err == nil {
		t.Error("Remove deleted a directory that is not empty")
	}
	if err := ws.Remove("."); err == nil {
		t.Error("Remove deleted the workspace root")
	}
	if err := ws.Remove("../outside.txt"); err == nil {
		t.Error("Remove accepted a path outside the root")
	}
}

func TestWorkspaceBoundsAnOperationByItsTimeout(t *testing.T) {
	fs := newFakeFS()
	fs.delay = 60 * time.Millisecond
	ws, _ := newWorkspace(fs)
	ws.cfg.Timeout = 10 * time.Millisecond

	_, err := ws.ReadFile("a.txt")
	if err == nil {
		t.Fatal("ReadFile waited for a slow operation")
	}
	if !strings.Contains(err.Error(), "did not finish in") {
		t.Errorf("ReadFile error = %q, want a timeout", err)
	}
}

func TestWorkspaceReconnectsAfterADroppedConnection(t *testing.T) {
	attempts := 0
	ws := &Workspace{cfg: Config{Timeout: time.Second}.withDefaults()}
	ws.dial = func(context.Context) (*remote, error) {
		attempts++
		fs := newFakeFS()
		if attempts == 1 {
			// The first connection is already gone.
			fs.fail = io.EOF
		}
		return fakeRemote(testRoot, fs), nil
	}
	data, err := ws.ReadFile("a.txt")
	if err != nil {
		t.Fatalf("ReadFile after a dropped connection = %v", err)
	}
	if string(data) != "privet" {
		t.Errorf("ReadFile = %q, want %q", data, "privet")
	}
	if attempts != 2 {
		t.Errorf("dial opened %d connections, want 2", attempts)
	}
}

func TestWorkspaceReportsAFailedReconnect(t *testing.T) {
	attempts := 0
	ws := &Workspace{cfg: Config{Timeout: time.Second}.withDefaults()}
	ws.dial = func(context.Context) (*remote, error) {
		attempts++
		if attempts > 1 {
			return nil, errors.New("fake: the host is unreachable")
		}
		fs := newFakeFS()
		fs.fail = io.ErrUnexpectedEOF
		return fakeRemote(testRoot, fs), nil
	}
	_, err := ws.ReadFile("a.txt")
	if err == nil {
		t.Fatal("ReadFile succeeded although the connection could not be reopened")
	}
	if !strings.Contains(err.Error(), "could not be reopened") {
		t.Errorf("ReadFile error = %q, want it to report the failed reconnect", err)
	}
	if attempts != 2 {
		t.Errorf("dial was tried %d times, want 2", attempts)
	}
}

func TestWorkspaceReopensAfterClose(t *testing.T) {
	fs := newFakeFS()
	ws, dials := newWorkspace(fs)
	if _, err := ws.ReadFile("a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := ws.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.ReadFile("a.txt"); err != nil {
		t.Fatal(err)
	}
	if *dials != 2 {
		t.Errorf("dial opened %d connections, want the workspace to reopen after Close", *dials)
	}
}
