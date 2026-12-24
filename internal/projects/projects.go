// Package projects holds the project folders of the interface chat: the
// folders the user granted access to and the one that is active. The active
// folder is the workspace the roles' file tools operate in; an empty current
// is the plain chat without a folder. The list lives in a small versioned JSON
// file next to the settings, so a restart keeps it; a new chat starts empty and
// the user grants folders from the interface.
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Version is the format version this package writes and accepts.
const Version = 1

// FileName is the name of the project file, next to the settings.
const FileName = "projects.json"

// Doc is the whole project file: the granted folders and the active one.
type Doc struct {
	Version  int      `json:"version"`
	Current  string   `json:"current"`
	Projects []string `json:"projects"`
}

// LoadForHost keeps foreign absolute paths out of the local tool workspace.
// In particular, Windows would resolve /Users/... against the current drive.
// Return the actual file for subsequent selections and restarts as well.
func LoadForHost(path, initial string) (Doc, string, error) {
	doc, err := Load(path, initial)
	if err != nil || doc.Current == "" || filepath.IsAbs(doc.Current) {
		return doc, path, err
	}
	dir := filepath.Join(filepath.Dir(path), ".agentum")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Doc{}, path, err
	}
	local := filepath.Join(dir, "projects."+runtime.GOOS+".json")
	doc, err = Load(local, initial)
	if err == nil && doc.Current != "" && !filepath.IsAbs(doc.Current) {
		err = fmt.Errorf("projects: путь в %s не является абсолютным", local)
	}
	return doc, local, err
}

// Load reads the project file. A missing file is seeded from initial — the
// workspace the run began in — and written back, so the first start keeps that
// folder as the first project; an empty initial seeds an empty chat. A broken
// or foreign-version file is an error, never a silent reset.
func Load(path, initial string) (Doc, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		doc := Doc{Version: Version, Current: initial}
		if initial != "" {
			doc.Projects = []string{initial}
		}
		if err := doc.Validate(); err != nil {
			return Doc{}, err
		}
		if err := Save(path, doc); err != nil {
			return Doc{}, err
		}
		return doc, nil
	}
	if err != nil {
		return Doc{}, err
	}
	return Parse(data)
}

// Parse decodes and validates the project document.
func Parse(data []byte) (Doc, error) {
	var doc Doc
	if err := json.Unmarshal(data, &doc); err != nil {
		return Doc{}, fmt.Errorf("projects: разбор файла: %w", err)
	}
	if doc.Version != Version {
		return Doc{}, fmt.Errorf("projects: неподдержанная версия файла %d (ожидалась %d)", doc.Version, Version)
	}
	if err := doc.Validate(); err != nil {
		return Doc{}, err
	}
	return doc, nil
}

// Validate checks the document: every project is a non-empty absolute path,
// the paths are unique, and the current folder is either empty — the plain
// chat — or one of the projects.
func (d Doc) Validate() error {
	seen := make(map[string]bool, len(d.Projects))
	for i, p := range d.Projects {
		p = strings.TrimSpace(p)
		switch {
		case p == "":
			return fmt.Errorf("projects: проект #%d: укажите путь", i+1)
		case seen[p]:
			return fmt.Errorf("projects: повторяющийся путь %q", p)
		}
		seen[p] = true
	}
	if d.Current != "" && !seen[d.Current] {
		return fmt.Errorf("projects: активная папка %q отсутствует в списке", d.Current)
	}
	return nil
}

// Add appends a project folder when it is not there yet, reporting whether the
// list changed. The path is expected to be absolute and clean.
func (d *Doc) Add(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" || d.has(path) {
		return false
	}
	if d.Projects == nil {
		d.Projects = []string{}
	}
	d.Projects = append(d.Projects, path)
	return true
}

// has reports whether the folder is already in the list.
func (d Doc) has(path string) bool {
	for _, p := range d.Projects {
		if p == path {
			return true
		}
	}
	return false
}

// SetCurrent makes a folder the active one; an empty path selects the plain
// chat. A non-empty folder is added to the list when missing, so selecting a
// freshly typed path keeps the document valid.
func (d *Doc) SetCurrent(path string) {
	d.Current = strings.TrimSpace(path)
	if d.Current != "" {
		d.Add(d.Current)
	}
}

// Marshal encodes the document for the file.
func (d Doc) Marshal() ([]byte, error) {
	out := Doc{Version: Version, Current: d.Current, Projects: d.Projects}
	if out.Projects == nil {
		out.Projects = []string{}
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Save writes the document atomically: a temporary file in the same directory
// is renamed over the target, so a failed write never leaves a half file.
func Save(path string, doc Doc) error {
	data, err := doc.Marshal()
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
