package automation

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/uuid"
)

// Each worker keeps ownership of its last validated files across revisions.
// Preserve duplicate new paths so checkChanges can reject them.
func mergeRevision(previous, updates []Change) []Change {
	if len(previous) == 0 {
		return updates
	}
	replaced := map[string]bool{}
	for _, f := range updates {
		replaced[f.Path] = true
	}
	for _, f := range previous {
		if !replaced[f.Path] {
			updates = append(updates, f)
		}
	}
	return updates
}

func candidateFiles(j Job) map[string]string {
	files := map[string]string{}
	for _, s := range j.Sources {
		files[s.Path] = s.Text
	}
	for _, f := range changes(j) {
		files[f.Path] = f.Content
	}
	return files
}
func exportNames(files map[string]string) []string {
	names := make([]string, 0, len(files))
	for p := range files {
		names = append(names, p)
	}
	sort.Strings(names)
	return names
}

func exportable(j Job) bool {
	if j.Spec.Mode != Developer {
		return false
	}
	switch j.State {
	case "completed":
		return true
	case "paused", "blocked", "needs_revision", "waiting_release", "waiting_plan", "cancelled", "rejected":
		return len(changes(j)) > 0
	}
	return false
}

// A draft is a separate, explicit export action. Neither this path nor
// saving a copy grants approval or changes the scheduler's state.
func (c *Controller) exportSnapshot(id string, version int64) (Job, error) {
	j, err := c.Get(id)
	if err != nil {
		return Job{}, err
	}
	if version != j.Version || !exportable(j) {
		return Job{}, conflict
	}
	if err = checkChanges(j, nil); err != nil {
		return Job{}, err
	}
	for _, s := range j.Sources {
		if !safeName(s.Path) {
			return Job{}, invalid
		}
	}
	return j, nil
}

func (c *Controller) Draft(id string, version int64) ([]byte, error) {
	j, err := c.exportSnapshot(id, version)
	if err != nil {
		return nil, err
	}
	if j.State == "completed" {
		return nil, conflict
	}
	return zipSnapshot(j, true)
}

func (c *Controller) SaveCopy(id string, version int64) (string, error) {
	j, err := c.exportSnapshot(id, version)
	if err != nil {
		return "", err
	}
	files := candidateFiles(j)
	if len(files) == 0 {
		return "", conflict
	}
	// Repeated clicks for the same revision should not create a directory
	// each time. If the user edited or removed the export, leave it alone.
	c.copyMu.Lock()
	defer c.copyMu.Unlock()
	key := fmt.Sprintf("%s/%d", id, version)
	if previous := c.lastCopies[key]; previous != "" && sameCopy(previous, files) {
		return previous, nil
	}
	label := "draft"
	if j.State == "completed" {
		label = "result"
	}
	name := fmt.Sprintf("Agentum-%s-v%d-%s", label, version, uuid.NewString()[:8])
	path, err := c.writeCandidate(name, files)
	if err == nil {
		if c.lastCopies == nil {
			c.lastCopies = map[string]string{}
		}
		c.lastCopies[key] = path
	}
	return path, err
}

func sameCopy(path string, files map[string]string) bool {
	root, err := os.OpenRoot(path)
	if err != nil {
		return false
	}
	defer root.Close()
	for name, want := range files {
		fi, err := root.Lstat(name)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != int64(len(want)) {
			return false
		}
		body, err := root.ReadFile(name)
		if err != nil || string(body) != want {
			return false
		}
	}
	return true
}

func (c *Controller) writeCandidate(name string, files map[string]string) (string, error) {
	// Both the destination and file list are derived on the server.
	if !filepath.IsLocal(name) || filepath.Base(name) != name || !strings.HasPrefix(name, "Agentum-") {
		return "", invalid
	}
	for path := range files {
		if !safeName(path) {
			return "", invalid
		}
	}
	root, err := os.OpenRoot(c.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err = root.Mkdir(name, 0700); err != nil {
		return "", err
	}
	dest, err := root.OpenRoot(name)
	if err != nil {
		_ = root.Remove(name)
		return "", err
	}
	// On failure remove only files created by this call, never a user's tree.
	var created []string
	var dirs []string
	ok := false
	defer func() {
		if ok {
			_ = dest.Close()
			return
		}
		for _, p := range created {
			_ = dest.Remove(p)
		}
		for i := len(dirs) - 1; i >= 0; i-- {
			_ = dest.Remove(dirs[i])
		}
		_ = dest.Close()
		_ = root.Remove(name)
	}()
	made := map[string]bool{}
	for _, p := range exportNames(files) {
		parts := strings.Split(p, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if !made[dir] {
				if err = dest.Mkdir(dir, 0700); err != nil {
					return "", err
				}
				made[dir] = true
				dirs = append(dirs, dir)
			}
		}
		f, err := dest.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		created = append(created, p)
		_, writeErr := io.WriteString(f, files[p])
		closeErr := f.Close()
		if writeErr != nil {
			return "", writeErr
		}
		if closeErr != nil {
			return "", closeErr
		}
	}
	ok = true
	return filepath.Join(c.root, name), nil
}
