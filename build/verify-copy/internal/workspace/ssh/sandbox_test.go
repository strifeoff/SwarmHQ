package sshfs

import (
	"strings"
	"testing"
)

const testRoot = "/home/user/proj"

func TestRelPath(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{"empty", "", "."},
		{"dot", ".", "."},
		{"root", testRoot, "."},
		{"file", "a.txt", "a.txt"},
		{"leading dot slash", "./a.txt", "a.txt"},
		{"nested", "sub/b.txt", "sub/b.txt"},
		{"inside stays inside", "sub/../a.txt", "a.txt"},
		{"redundant slashes", "sub//b.txt", "sub/b.txt"},
		{"absolute inside the root", testRoot + "/a.txt", "a.txt"},
		{"absolute root", testRoot, "."},
		{"trailing spaces are trimmed", " a.txt ", "a.txt"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := relPath(test.path, testRoot)
			if err != nil {
				t.Fatalf("relPath(%q) = %v", test.path, err)
			}
			if got != test.want {
				t.Errorf("relPath(%q) = %q, want %q", test.path, got, test.want)
			}
		})
	}
}

func TestRelPathRejectsEscapes(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{"parent", ".."},
		{"parent of a file", "../outside.txt"},
		{"climbs and returns", "sub/../../outside.txt"},
		{"absolute outside the root", "/etc/passwd"},
		{"absolute home", "/home/user/outside.txt"},
		{"root of the filesystem", "/"},
		{"NUL", "a\x00b"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := relPath(test.path, testRoot)
			if err == nil {
				t.Fatalf("relPath(%q) accepted the path", test.path)
			}
			if !strings.Contains(err.Error(), "escapes the workspace root") && !strings.Contains(err.Error(), "NUL") {
				t.Errorf("relPath(%q) error = %q, want a sandbox error", test.path, err)
			}
		})
	}
}

func TestTrimRootAndInside(t *testing.T) {
	tests := []struct {
		abs  string
		want string
	}{
		{testRoot, "."},
		{testRoot + "/", "."},
		{testRoot + "/a.txt", "a.txt"},
		{testRoot + "/sub/b.txt", "sub/b.txt"},
		{"/home/user", ""},
		{"/home/userx/a.txt", ""},
		{"/etc/passwd", ""},
		{"/", ""},
	}
	for _, test := range tests {
		if got := trimRoot(test.abs, testRoot); got != test.want {
			t.Errorf("trimRoot(%q) = %q, want %q", test.abs, got, test.want)
		}
	}
	if !insideRoot(testRoot, testRoot) {
		t.Error("insideRoot rejected the root itself")
	}
	if !insideRoot(testRoot, testRoot+"/sub/b.txt") {
		t.Error("insideRoot rejected a path below the root")
	}
	if insideRoot(testRoot, "/home/user") {
		t.Error("insideRoot accepted the parent of the root")
	}
}

func TestContained(t *testing.T) {
	for _, ok := range []string{"a.txt", "sub/b.txt"} {
		if !contained(ok) {
			t.Errorf("contained(%q) = false, want true", ok)
		}
	}
	// A lone "." is the root itself, which relPath handles before this check.
	for _, bad := range []string{"", ".", "..", "../a", "a/../..", "/etc/passwd"} {
		if contained(bad) {
			t.Errorf("contained(%q) = true, want false", bad)
		}
	}
}

func TestCanonicalResolvesSymlinks(t *testing.T) {
	fs := newFakeFS()
	// A link inside the root points at a file inside the root.
	fs.nodes[testRoot+"/link.txt"] = &fakeNode{link: "a.txt"}
	// A link that leaves the root.
	fs.nodes[testRoot+"/escape"] = &fakeNode{link: "/home/user"}

	got, err := canonical(fs, testRoot+"/link.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != testRoot+"/a.txt" {
		t.Errorf("canonical(link) = %q, want %q", got, testRoot+"/a.txt")
	}
	got, err = canonical(fs, testRoot+"/escape")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/home/user" {
		t.Errorf("canonical(escape) = %q, want the link target", got)
	}
}

func TestCanonicalResolvesTheDeepestExistingParent(t *testing.T) {
	fs := newFakeFS()
	fs.nodes[testRoot+"/link.txt"] = &fakeNode{link: "a.txt"}
	// The tail does not exist, so the parent is resolved and the tail appended.
	got, err := canonical(fs, testRoot+"/link.txt/new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if want := testRoot + "/a.txt/new.txt"; got != want {
		t.Errorf("canonical(new tail) = %q, want %q", got, want)
	}
}

func TestResolveStaysInsideTheRoot(t *testing.T) {
	fs := newFakeFS()
	r := fakeRemote(testRoot, fs)

	for path, want := range map[string]string{
		"":                  testRoot,
		".":                 testRoot,
		"a.txt":             testRoot + "/a.txt",
		"./a.txt":           testRoot + "/a.txt",
		"sub":               testRoot + "/sub",
		"sub/b.txt":         testRoot + "/sub/b.txt",
		testRoot + "/a.txt": testRoot + "/a.txt",
	} {
		got, err := r.resolve(path)
		if err != nil {
			t.Errorf("resolve(%q) = %v", path, err)
			continue
		}
		if got != want {
			t.Errorf("resolve(%q) = %q, want %q", path, got, want)
		}
	}

	// A symlink that leaves the root cannot be resolved, even when its target
	// exists on the host.
	fs.nodes["/etc"] = &fakeNode{dir: true}
	fs.nodes["/etc/passwd"] = &fakeNode{data: []byte("root:x:0:0")}
	fs.nodes[testRoot+"/escape"] = &fakeNode{link: "/etc"}
	if _, err := r.resolve("escape/passwd"); err == nil {
		t.Error("resolve followed a symlink out of the root")
	}
	for _, path := range []string{"..", "../x", "/etc/passwd", "sub/../../x"} {
		if _, err := r.resolve(path); err == nil {
			t.Errorf("resolve(%q) accepted a path outside the root", path)
		}
	}
}

func TestDescribeRootAndChild(t *testing.T) {
	fs := newFakeFS()
	r := fakeRemote(testRoot, fs)

	root, err := r.resolve(".")
	if err != nil {
		t.Fatal(err)
	}
	info, err := fs.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if entry := describe(testRoot, root, info); entry.Path != "." || entry.Name != "." || !entry.Dir {
		t.Errorf("describe(root) = %+v, want the root as \".\"", entry)
	}

	child, err := r.resolve("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	info, err = fs.Stat(child)
	if err != nil {
		t.Fatal(err)
	}
	entry := describe(testRoot, child, info)
	if entry.Path != "a.txt" || entry.Name != "a.txt" || entry.Dir || entry.Size != int64(len("privet")) {
		t.Errorf("describe(a.txt) = %+v", entry)
	}
}
