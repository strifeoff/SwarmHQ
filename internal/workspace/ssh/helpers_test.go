package sshfs

import (
	"errors"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// fakeFS is an in-memory stand-in for the SFTP server, so the sandbox and the
// file operations are tested without a network. Paths are slash-separated and
// always absolute, like on a POSIX host.
type fakeFS struct {
	nodes map[string]*fakeNode
	// home is what Getwd reports.
	home string
	// delay makes every operation sleep, to test the operation timeout.
	delay time.Duration
	// fail makes every operation fail with this error, to test the reconnect.
	fail error
	// calls counts the operations, so a test can tell a retry from a first try.
	calls int
}

// fakeNode is one file, directory, or symlink of the fake file system.
type fakeNode struct {
	dir     bool
	data    []byte
	link    string
	modTime time.Time
}

// newFakeFS returns a file system with a home directory and one project root.
func newFakeFS() *fakeFS {
	fs := &fakeFS{nodes: map[string]*fakeNode{}, home: "/home/user"}
	stamp := time.Unix(1700000000, 0)
	fs.nodes["/home/user"] = &fakeNode{dir: true, modTime: stamp}
	fs.nodes["/home/user/proj"] = &fakeNode{dir: true, modTime: stamp}
	fs.nodes["/home/user/proj/a.txt"] = &fakeNode{data: []byte("privet"), modTime: stamp}
	fs.nodes["/home/user/proj/sub"] = &fakeNode{dir: true, modTime: stamp}
	fs.nodes["/home/user/proj/sub/b.txt"] = &fakeNode{data: []byte("bb"), modTime: stamp}
	return fs
}

// node returns the node at a path and whether it exists.
func (f *fakeFS) node(p string) (*fakeNode, bool) {
	node, ok := f.nodes[path.Clean(p)]
	return node, ok
}

// prepare is the bookkeeping every operation starts with.
func (f *fakeFS) prepare() error {
	f.calls++
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	return f.fail
}

// Getwd returns the home directory the session starts in.
func (f *fakeFS) Getwd() (string, error) {
	if err := f.prepare(); err != nil {
		return "", err
	}
	return f.home, nil
}

// RealPath resolves the symlinks of an existing path the way a server does: a
// path that does not exist is an error.
func (f *fakeFS) RealPath(p string) (string, error) {
	if err := f.prepare(); err != nil {
		return "", err
	}
	clean := path.Clean(p)
	for round := 0; ; round++ {
		node, ok := f.node(clean)
		if !ok {
			return "", errors.New("sftp: no such file")
		}
		if node.link == "" {
			return clean, nil
		}
		if round > 8 {
			return "", errors.New("sftp: too many symbolic links")
		}
		target := node.link
		if !path.IsAbs(target) {
			target = path.Join(path.Dir(clean), target)
		}
		clean = path.Clean(target)
	}
}

// Stat describes a path, following symlinks.
func (f *fakeFS) Stat(p string) (os.FileInfo, error) {
	if err := f.prepare(); err != nil {
		return nil, err
	}
	real, err := f.RealPath(p)
	if err != nil {
		return nil, err
	}
	node, _ := f.node(real)
	return &fakeInfo{name: path.Base(real), node: node}, nil
}

// Lstat describes a path itself, without following a symlink.
func (f *fakeFS) Lstat(p string) (os.FileInfo, error) {
	if err := f.prepare(); err != nil {
		return nil, err
	}
	node, ok := f.node(p)
	if !ok {
		return nil, errors.New("sftp: no such file")
	}
	return &fakeInfo{name: path.Base(path.Clean(p)), node: node}, nil
}

// ReadDir lists the direct children of a directory, sorted by name.
func (f *fakeFS) ReadDir(p string) ([]os.FileInfo, error) {
	if err := f.prepare(); err != nil {
		return nil, err
	}
	real, err := f.RealPath(p)
	if err != nil {
		return nil, err
	}
	node, ok := f.node(real)
	if !ok {
		return nil, errors.New("sftp: no such file")
	}
	if !node.dir {
		return nil, errors.New("sftp: not a directory")
	}
	prefix := strings.TrimSuffix(real, "/") + "/"
	var entries []os.FileInfo
	for name, child := range f.nodes {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		if rest == "" || strings.Contains(rest, "/") {
			continue
		}
		entries = append(entries, &fakeInfo{name: rest, node: child})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

// MkdirAll creates a directory and its parents.
func (f *fakeFS) MkdirAll(p string) error {
	if err := f.prepare(); err != nil {
		return err
	}
	clean := path.Clean(p)
	for {
		if _, ok := f.node(clean); ok {
			return nil
		}
		if clean == "/" {
			return errors.New("sftp: cannot create /")
		}
		f.nodes[clean] = &fakeNode{dir: true, modTime: time.Unix(1700000000, 0)}
		parent := path.Dir(clean)
		if parent == clean {
			return nil
		}
		clean = parent
	}
}

// Remove deletes a file or a symlink.
func (f *fakeFS) Remove(p string) error {
	if err := f.prepare(); err != nil {
		return err
	}
	node, ok := f.node(p)
	if !ok {
		return errors.New("sftp: no such file")
	}
	if node.dir {
		return errors.New("sftp: directory not empty")
	}
	delete(f.nodes, path.Clean(p))
	return nil
}

// RemoveDirectory deletes an empty directory.
func (f *fakeFS) RemoveDirectory(p string) error {
	if err := f.prepare(); err != nil {
		return err
	}
	clean := path.Clean(p)
	node, ok := f.node(clean)
	if !ok {
		return errors.New("sftp: no such file")
	}
	if !node.dir {
		return errors.New("sftp: not a directory")
	}
	if children := f.children(clean); len(children) > 0 {
		return errors.New("sftp: directory not empty")
	}
	delete(f.nodes, clean)
	return nil
}

// children returns the direct children of a directory.
func (f *fakeFS) children(dir string) []string {
	prefix := strings.TrimSuffix(path.Clean(dir), "/") + "/"
	var found []string
	for name := range f.nodes {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		if rest == "" || strings.Contains(rest, "/") {
			continue
		}
		found = append(found, rest)
	}
	return found
}

// OpenFile opens an existing file for reading.
func (f *fakeFS) OpenFile(p string, _ int) (fileAPI, error) {
	if err := f.prepare(); err != nil {
		return nil, err
	}
	real, err := f.RealPath(p)
	if err != nil {
		return nil, err
	}
	node, ok := f.node(real)
	if !ok {
		return nil, errors.New("sftp: no such file")
	}
	if node.dir {
		return nil, errors.New("sftp: is a directory")
	}
	return &fakeFile{fs: f, name: real, data: append([]byte(nil), node.data...)}, nil
}

// Create truncates a file and opens it for writing, creating it when needed. A
// symlink is followed, like on a real server.
func (f *fakeFS) Create(p string) (fileAPI, error) {
	if err := f.prepare(); err != nil {
		return nil, err
	}
	clean := path.Clean(p)
	if real, err := f.RealPath(p); err == nil {
		clean = real
	}
	if node, ok := f.node(clean); ok && node.dir {
		return nil, errors.New("sftp: is a directory")
	}
	f.nodes[clean] = &fakeNode{modTime: time.Unix(1700000000, 0)}
	return &fakeFile{fs: f, name: clean, writing: true}, nil
}

// fakeFile is one open file of the fake file system.
type fakeFile struct {
	fs      *fakeFS
	name    string
	data    []byte
	pos     int
	writing bool
	closed  bool
}

func (f *fakeFile) Read(p []byte) (int, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	if f.pos >= len(f.data) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.pos:])
	f.pos += n
	return n, nil
}

func (f *fakeFile) Write(p []byte) (int, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	node, ok := f.fs.node(f.name)
	if !ok {
		return 0, errors.New("sftp: no such file")
	}
	node.data = append(node.data, p...)
	return len(p), nil
}

func (f *fakeFile) Stat() (os.FileInfo, error) {
	node, ok := f.fs.node(f.name)
	if !ok {
		return nil, errors.New("sftp: no such file")
	}
	return &fakeInfo{name: path.Base(f.name), node: node}, nil
}

func (f *fakeFile) Close() error {
	f.closed = true
	return nil
}

// fakeInfo is the os.FileInfo of a fake node.
type fakeInfo struct {
	name string
	node *fakeNode
}

func (i *fakeInfo) Name() string       { return i.name }
func (i *fakeInfo) Size() int64        { return int64(len(i.node.data)) }
func (i *fakeInfo) Mode() os.FileMode  { return fileMode(i.node) }
func (i *fakeInfo) ModTime() time.Time { return i.node.modTime }
func (i *fakeInfo) IsDir() bool        { return i.node.dir }
func (i *fakeInfo) Sys() any           { return nil }

// fileMode maps a fake node to the file mode the workspace checks.
func fileMode(node *fakeNode) os.FileMode {
	switch {
	case node.link != "":
		return os.ModeSymlink | 0o777
	case node.dir:
		return os.ModeDir | 0o755
	default:
		return 0o644
	}
}

// fakeSession is one command of the fake host.
type fakeSession struct {
	// command is what the session was started with.
	command string
	// code and err are what Wait reports.
	code int
	err  error
	// output is copied to the writer given to Start.
	output string
	// release unblocks Wait, so a stopped command can be tested.
	release chan struct{}
	// killed records that Kill was called.
	killed bool
	// closed records that Close was called.
	closed bool
}

func (s *fakeSession) Start(out io.Writer, command string) error {
	s.command = command
	if s.output != "" {
		if _, err := io.WriteString(out, s.output); err != nil {
			return err
		}
	}
	return nil
}

func (s *fakeSession) Wait() (int, error) {
	if s.release != nil {
		<-s.release
	}
	return s.code, s.err
}

func (s *fakeSession) Kill() error {
	s.killed = true
	return nil
}

func (s *fakeSession) Close() error {
	s.closed = true
	return nil
}

// fakeConn hands out the sessions prepared for a test.
type fakeConn struct {
	sessions []*fakeSession
	closed   bool
}

func (c *fakeConn) newSession() (sessionAPI, error) {
	if len(c.sessions) == 0 {
		return nil, errors.New("fake: no session prepared")
	}
	session := c.sessions[0]
	c.sessions = c.sessions[1:]
	return session, nil
}

func (c *fakeConn) Close() error {
	c.closed = true
	return nil
}

// fakeRemote builds a workspace connection over the fake file system, with one
// session prepared to hand out.
func fakeRemote(root string, fs *fakeFS) *remote {
	return &remote{conn: &fakeConn{sessions: []*fakeSession{{}}}, files: fs, root: path.Clean(root), home: fs.home, server: "SSH-2.0-fake"}
}
