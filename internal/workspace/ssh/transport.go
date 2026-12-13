package sshfs

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// connAPI is the part of the SSH connection the workspace uses.
type connAPI interface {
	// newSession starts one command on the host.
	newSession() (sessionAPI, error)
	// Close ends the connection.
	Close() error
}

// sessionAPI is one command running on the host.
type sessionAPI interface {
	// Start runs cmd, copying its standard output and standard error to out.
	Start(out io.Writer, cmd string) error
	// Wait blocks until the command ends and returns its exit code. A non-zero
	// code is a result, not an error; an error means the command ended in a way
	// the host did not report, or the connection broke.
	Wait() (int, error)
	// Kill stops the command.
	Kill() error
	// Close releases the session.
	Close() error
}

// filesAPI is the part of SFTP the workspace uses.
type filesAPI interface {
	// OpenFile opens a file for reading.
	OpenFile(path string, flag int) (fileAPI, error)
	// Create truncates or creates a file for writing.
	Create(path string) (fileAPI, error)
	// Stat describes a path, following symlinks.
	Stat(path string) (os.FileInfo, error)
	// Lstat describes a path itself, without following a symlink.
	Lstat(path string) (os.FileInfo, error)
	// RealPath resolves symlinks in a path.
	RealPath(path string) (string, error)
	// Getwd returns the directory the session starts in, which is the home of
	// the account on the usual servers.
	Getwd() (string, error)
	// ReadDir lists the direct children of a directory.
	ReadDir(path string) ([]os.FileInfo, error)
	// MkdirAll creates a directory and its parents.
	MkdirAll(path string) error
	// Remove deletes a file or a symlink.
	Remove(path string) error
	// RemoveDirectory deletes an empty directory.
	RemoveDirectory(path string) error
}

// fileAPI is one open file.
type fileAPI interface {
	io.Reader
	io.Writer
	io.Closer
	// Stat describes the open file.
	Stat() (os.FileInfo, error)
}

// sshConn adapts an SSH client to connAPI.
type sshConn struct{ client *ssh.Client }

func (c sshConn) newSession() (sessionAPI, error) {
	session, err := c.client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("workspace: ssh: session: %w", err)
	}
	return &sshSession{session: session}, nil
}

func (c sshConn) Close() error { return c.client.Close() }

// sshSession runs one command through an SSH session. The command is started
// without waiting for it, so a caller can stop it when its deadline passes.
type sshSession struct{ session *ssh.Session }

func (s *sshSession) Start(out io.Writer, cmd string) error {
	s.session.Stdout = out
	s.session.Stderr = out
	if err := s.session.Start(cmd); err != nil {
		return fmt.Errorf("workspace: ssh: command did not start: %w", err)
	}
	return nil
}

func (s *sshSession) Wait() (int, error) {
	err := s.session.Wait()
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		// A non-zero code is the answer of the command, not a failure.
		return exit.ExitStatus(), nil
	}
	if err != nil {
		return -1, fmt.Errorf("workspace: ssh: command: %w", err)
	}
	return 0, nil
}

func (s *sshSession) Kill() error {
	// Not every server accepts signals over SSH; closing the session stops the
	// command either way.
	_ = s.session.Signal(ssh.SIGKILL)
	return s.session.Close()
}

func (s *sshSession) Close() error { return s.session.Close() }

// sftpFiles adapts an SFTP client to filesAPI.
type sftpFiles struct{ client *sftp.Client }

func (f sftpFiles) OpenFile(path string, flag int) (fileAPI, error) {
	file, err := f.client.OpenFile(path, flag)
	if err != nil {
		return nil, err
	}
	return file, nil
}

func (f sftpFiles) Create(path string) (fileAPI, error) {
	file, err := f.client.Create(path)
	if err != nil {
		return nil, err
	}
	return file, nil
}

func (f sftpFiles) Stat(path string) (os.FileInfo, error) { return f.client.Stat(path) }

func (f sftpFiles) Lstat(path string) (os.FileInfo, error) { return f.client.Lstat(path) }

func (f sftpFiles) RealPath(path string) (string, error) { return f.client.RealPath(path) }

func (f sftpFiles) Getwd() (string, error) { return f.client.Getwd() }

func (f sftpFiles) ReadDir(path string) ([]os.FileInfo, error) { return f.client.ReadDir(path) }

func (f sftpFiles) MkdirAll(path string) error { return f.client.MkdirAll(path) }

func (f sftpFiles) Remove(path string) error { return f.client.Remove(path) }

func (f sftpFiles) RemoveDirectory(path string) error { return f.client.RemoveDirectory(path) }
