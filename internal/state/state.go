// Package state persists one run of an Agentum project inside the workspace:
// the event journal is appended to the state directory of the run with size
// rotation, and the history of every slot session is kept next to it, so the
// next run picks the slots up where the last one left off. Every run belongs
// to a contour: the "stable" contour keeps its state in the classic
// <root>/.agentum directory, and every other contour keeps its own
// <root>/.agentum-<contour> directory, so the sessions of different contours
// never see each other. Opening the journal writer also claims the directory
// with a lock file holding the PID of the process: a second writer of the
// same directory is refused while the first one lives, and a lock left by a
// dead process is reused. Every file stays inside the root it is given: a
// slot role and a contour name are sanitized before they become file names,
// and the formats are versioned so a reader can refuse one it does not
// understand.
package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
)

// The names and the format version of the persisted state. Every record and
// session file carries FormatVersion; a reader refuses a higher one.
const (
	// DirName is the directory the stable contour keeps its state in, inside
	// the workspace; the other contours use DirName+"-"+contour.
	DirName = ".agentum"
	// ContourStable is the name of the default contour, the one the classic
	// .agentum directory belongs to.
	ContourStable = "stable"
	// JournalName is the journal file inside the state directory.
	JournalName = "journal.jsonl"
	// JournalPrevName is the journal rotated out of the way, kept next to it.
	JournalPrevName = "journal.prev.jsonl"
	// SessionsDirName holds one history file per slot.
	SessionsDirName = "sessions"
	// LockName is the lock file that claims the state directory for the
	// process holding it.
	LockName = "lock"
	// PIDName is the file a running interface writes its process identifier
	// into, so a start can tell whether one is already up.
	PIDName = "ui.pid"
	// FormatVersion is the version every persisted record carries.
	FormatVersion = 1
)

// DefaultMaxJournalBytes is the size at which the journal rotates: the full
// file moves to journal.prev.jsonl (replacing the previous one) and a fresh
// file starts.
const DefaultMaxJournalBytes int64 = 8 << 20

// SanitizeContour renders a contour name into the single directory-name part
// it becomes: every character outside letters, digits, dot, dash, and
// underscore becomes an underscore, and an empty name is the stable contour.
func SanitizeContour(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ContourStable
	}
	out := make([]rune, 0, len(name))
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			out = append(out, r)
		default:
			out = append(out, '_')
		}
	}
	return string(out)
}

// Dir returns the state directory of one contour of the workspace rooted at
// root: the classic .agentum for the stable contour, so existing runs keep
// their state, and .agentum-<contour> for every other one.
func Dir(root, contour string) string {
	if SanitizeContour(contour) == ContourStable {
		return filepath.Join(root, DirName)
	}
	return filepath.Join(root, DirName+"-"+SanitizeContour(contour))
}

// JournalPath returns the journal file of one contour of the workspace rooted
// at root.
func JournalPath(root, contour string) string { return filepath.Join(Dir(root, contour), JournalName) }

// SessionsDir returns the directory the session history files of one contour
// live in.
func SessionsDir(root, contour string) string {
	return filepath.Join(Dir(root, contour), SessionsDirName)
}

// SessionPath returns the history file of one slot inside the state directory
// of the contour at root. The role is sanitized: every character outside
// letters, digits, dot, dash, and underscore becomes an underscore, so a role
// can never turn the file name into a path that leaves the directory. An
// empty role is refused.
func SessionPath(root, contour, role string) (string, error) {
	name := make([]rune, 0, len(role))
	for _, r := range role {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			name = append(name, r)
		default:
			name = append(name, '_')
		}
	}
	if len(name) == 0 {
		return "", fmt.Errorf("state: slot role %q cannot name a session file", role)
	}
	return filepath.Join(SessionsDir(root, contour), string(name)+".json"), nil
}

// journalRecord is the on-disk shape of one journal line: the format version
// next to the event fields.
type journalRecord struct {
	Version int `json:"version"`
	agentlog.Event
}

// JournalWriter appends journal events as one versioned JSON record per line.
// When a record would push the file past its size limit, the file rotates:
// the old content moves to journal.prev.jsonl and a fresh file starts. It is
// safe for concurrent use, so several slots may record through one writer.
// Opening a writer claims its directory with the contour lock, so a second
// process writing the same directory is refused while this one lives.
type JournalWriter struct {
	path     string
	prev     string
	maxBytes int64
	lock     lock

	mu   sync.Mutex
	file *os.File
	size int64
}

// OpenJournalWriter opens the journal file inside dir, creating the directory
// when needed, and claims dir with the contour lock: when a living process
// already holds it, ErrBusy is returned and nothing is opened. Appending
// starts right away; an existing file keeps its content and grows. A
// non-positive maxBytes uses DefaultMaxJournalBytes.
func OpenJournalWriter(dir string, maxBytes int64) (*JournalWriter, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("state: create %s: %w", dir, err)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxJournalBytes
	}
	w := &JournalWriter{
		path:     filepath.Join(dir, JournalName),
		prev:     filepath.Join(dir, JournalPrevName),
		maxBytes: maxBytes,
	}
	claim, err := acquireLock(dir)
	if err != nil {
		return nil, err
	}
	w.lock = claim
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		w.lock.release()
		w.lock = lock{}
		return nil, fmt.Errorf("state: open journal: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		w.lock.release()
		w.lock = lock{}
		return nil, fmt.Errorf("state: journal size: %w", err)
	}
	w.file, w.size = f, info.Size()
	return w, nil
}

// Append writes one event as a single line. A record that would push the file
// past the size limit rotates the file first, so the limit holds between
// rotations; an event larger than the limit still gets one line of its own.
func (w *JournalWriter) Append(ev agentlog.Event) error {
	data, err := json.Marshal(journalRecord{Version: FormatVersion, Event: ev})
	if err != nil {
		return fmt.Errorf("state: encode journal event: %w", err)
	}
	line := append(data, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return errors.New("state: journal writer is closed")
	}
	if w.size > 0 && w.size+int64(len(line)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return err
		}
	}
	if _, err := w.file.Write(line); err != nil {
		return fmt.Errorf("state: write journal: %w", err)
	}
	w.size += int64(len(line))
	return nil
}

// rotate moves the full journal aside and opens a fresh file. It runs under
// the writer lock.
func (w *JournalWriter) rotate() error {
	if err := w.file.Close(); err != nil {
		return fmt.Errorf("state: close journal for rotation: %w", err)
	}
	if err := os.Rename(w.path, w.prev); err != nil {
		return fmt.Errorf("state: rotate journal: %w", err)
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("state: open fresh journal: %w", err)
	}
	w.file, w.size = f, 0
	return nil
}

// Close flushes and closes the journal file and releases the contour lock.
// It is safe to call more than once.
func (w *JournalWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lock.release()
	w.lock = lock{}
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

// ReadJournal reads up to limit newest events from the journal file, oldest
// first; a non-positive limit reads all of them. Lines that fail to decode,
// and records from a newer or unknown format version, are skipped, so a
// partially written last line does not lose the rest. A missing file is not
// an error: it is the first run.
func ReadJournal(path string, limit int) ([]agentlog.Event, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("state: read journal: %w", err)
	}
	var events []agentlog.Event
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var rec journalRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if rec.Version <= 0 || rec.Version > FormatVersion {
			continue
		}
		events = append(events, rec.Event)
	}
	if limit > 0 && len(events) > limit {
		events = events[len(events)-limit:]
	}
	return events, nil
}

// Session is a slot history read back from disk: the conversation, plus the
// model and the workspace it was held under, so a run can refuse to pick it
// up when either changed.
type Session struct {
	Updated   time.Time
	Model     string
	Workspace string
	History   []core.Message
}

// sessionFile is the on-disk shape of one session file.
type sessionFile struct {
	Version   int           `json:"version"`
	Updated   time.Time     `json:"updated"`
	Model     string        `json:"model"`
	Workspace string        `json:"workspace"`
	History   []wireMessage `json:"history"`
	// ImageCount tells a reader that the history carried image attachments
	// the file itself no longer holds: they are kept in the image store of
	// the state directory, not inline in the session.
	ImageCount int `json:"imageCount,omitempty"`
}

// maxInlineImageURL is how long a data URL may be and still live inside the
// session file. The interface attaches up to 8 MiB files, and a history of
// them would turn one session into tens of megabytes of base64 that every
// load has to parse; a longer image is kept in the image store instead.
const maxInlineImageURL = 256 << 10

// wireMessage is the on-disk shape of one chat message. The wire format of
// core.Message drops the images, while the persisted history must keep them,
// so the state package stores every field explicitly.
type wireMessage struct {
	Role       string          `json:"role"`
	Content    string          `json:"content"`
	ToolCalls  []core.ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Images     []string        `json:"images,omitempty"`
}

// SaveSession writes the history of one slot into its file inside the state
// directory of the contour at root, together with the model reference and
// the workspace the session was held under. Messages are stored in full,
// images included. The file is written through a temporary one, so a failed
// write never leaves a half session behind.
func SaveSession(root, contour, role, model, workspace string, history []core.Message) error {
	path, err := SessionPath(root, contour, role)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("state: create %s: %w", SessionsDir(root, contour), err)
	}
	file := sessionFile{Version: FormatVersion, Updated: time.Now(), Model: model, Workspace: workspace}
	for _, m := range history {
		wm := wireMessage{
			Role:       m.Role,
			Content:    m.Content,
			ToolCalls:  m.ToolCalls,
			ToolCallID: m.ToolCallID,
		}
		// The attachments are split: a small image stays inline, a big one
		// moves to the image store, so one session file never turns into the
		// sum of every picture the conversation carried.
		for _, img := range m.Images {
			if len(img) <= maxInlineImageURL {
				wm.Images = append(wm.Images, img)
				continue
			}
			id, err := writeImageStore(root, contour, img)
			if err != nil {
				return err
			}
			file.ImageCount++
			wm.Images = append(wm.Images, imageStoreRefPrefix+id)
		}
		file.History = append(file.History, wm)
	}
	data, err := json.Marshal(file)
	if err != nil {
		return fmt.Errorf("state: encode session %s: %w", role, err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("state: write session %s: %w", role, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("state: replace session %s: %w", role, err)
	}
	return nil
}

// LoadSession reads the persisted history of one slot of the contour at root.
// A missing or broken file is an error the caller treats as "nothing to pick
// up"; a file from a newer format version is refused, because its history
// cannot be trusted.
func LoadSession(root, contour, role string) (Session, error) {
	path, err := SessionPath(root, contour, role)
	if err != nil {
		return Session{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Session{}, fmt.Errorf("state: read session %s: %w", role, err)
	}
	var file sessionFile
	if err := json.Unmarshal(data, &file); err != nil {
		return Session{}, fmt.Errorf("state: session %s is corrupt: %w", role, err)
	}
	if file.Version <= 0 || file.Version > FormatVersion {
		return Session{}, fmt.Errorf("state: session %s: format version %d is not supported", role, file.Version)
	}
	sess := Session{Updated: file.Updated, Model: file.Model, Workspace: file.Workspace}
	for _, m := range file.History {
		msg := core.Message{
			Role:       m.Role,
			Content:    m.Content,
			ToolCalls:  m.ToolCalls,
			ToolCallID: m.ToolCallID,
		}
		for _, img := range m.Images {
			// A store reference is read back from the image store; a lost or
			// broken store only drops that one attachment.
			if id, ok := strings.CutPrefix(img, imageStoreRefPrefix); ok {
				data, err := readImageStore(root, contour, id)
				if err != nil {
					continue
				}
				img = data
			}
			msg.Images = append(msg.Images, img)
		}
		sess.History = append(sess.History, msg)
	}
	return sess, nil
}

// PIDPath returns the file the running interface of one contour records its
// process identifier in.
func PIDPath(root, contour string) string { return filepath.Join(Dir(root, contour), PIDName) }

// WritePID records the process identifier of a running interface in the state
// directory of one contour, creating the directory when needed. It is a
// record, not a claim: a start that finds one simply learns that an interface
// is already up, and a stale one — left by a run that was killed — is
// overwritten by the next start.
func WritePID(root, contour string, pid int) error {
	dir := Dir(root, contour)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("state: create %s: %w", dir, err)
	}
	if pid <= 0 {
		return errors.New("state: a process identifier must be positive")
	}
	path := filepath.Join(dir, PIDName)
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		return fmt.Errorf("state: write %s: %w", path, err)
	}
	return nil
}

// RemovePID drops the record of a running interface. A record that is already
// gone is not an error: the run may have been killed before it could clean up,
// and the next start overwrites the file anyway.
func RemovePID(root, contour string) error {
	if err := os.Remove(PIDPath(root, contour)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("state: remove %s: %w", PIDPath(root, contour), err)
	}
	return nil
}

// ReadPID returns the process identifier recorded for one contour. The second
// result is false when there is no record, or when it holds something that is
// not a number: a damaged file means no known interface, never a wrong one.
func ReadPID(root, contour string) (int, bool) {
	data, err := os.ReadFile(PIDPath(root, contour))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}
