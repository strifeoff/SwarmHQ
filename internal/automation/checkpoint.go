package automation

import (
	"agentum/internal/diff"
	"agentum/internal/foundation"
	"errors"
	"github.com/google/uuid"
	"io/fs"
	"maps"
	"os"
	"path"
	"strings"
)

func candidateChanges(j Job) map[string]string {
	files := map[string]string{}
	for _, f := range changes(j) {
		files[f.Path] = f.Content
	}
	for _, s := range j.Sources {
		if v, ok := files[s.Path]; ok && v == s.Text {
			delete(files, s.Path)
		}
	}
	return files
}
func originals(j Job) map[string]string {
	before := map[string]string{}
	for _, s := range j.Sources {
		before[s.Path] = s.Text
	}
	return before
}
func (c *Controller) Patch(id string, version int64, undo bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs[id]
	if !ok || version != j.Version || j.Spec.Mode != Developer {
		return "", conflict
	}
	if undo {
		if !j.Applied || j.RolledBack {
			return "", conflict
		}
		if err := c.writePatch(&j, true); err != nil {
			return "", err
		}
		return "", c.save(&j, "workspace.undo")
	}
	var b strings.Builder
	before, after := originals(j), candidateChanges(j)
	for _, p := range exportNames(after) {
		b.WriteString("--- " + p + "\n+++ " + p + "\n" + diff.Unified(before[p], after[p], 3) + "\n")
		if b.Len() > 256<<10 {
			b.WriteString("… остальной diff скрыт")
			break
		}
	}
	return b.String(), nil
}
func projectBase(dir string, files map[string]string) map[string]string {
	_, sources := scanProject(dir, "", 1024)
	hashes := map[string]string{}
	for p, s := range sources {
		hashes[p] = s.Hash
		if _, ok := files[p]; files != nil && !ok {
			files[p] = s.Text
		}
	}
	return hashes
}
func matches(root *os.Root, p string, expected map[string]string) bool {
	if !safeName(p) {
		return false
	}
	for parent := path.Dir(p); parent != "."; parent = path.Dir(parent) {
		info, e := root.Lstat(parent)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	text, exists := expected[p]
	if !exists {
		_, err := root.Lstat(p)
		return os.IsNotExist(err)
	}
	s, err := read(root, p)
	return err == nil && s.Text == text
}
func replace(root *os.Root, p string, from, to map[string]string) error {
	if !matches(root, p, from) {
		return foundation.ErrSource
	}
	content, exists := to[p]
	if !exists {
		return root.Remove(p)
	}
	if err := root.MkdirAll(path.Dir(p), 0755); err != nil {
		return err
	}
	mode := fs.FileMode(0644)
	if info, e := root.Lstat(p); e == nil {
		mode = info.Mode().Perm()
	}
	tmp := path.Join(path.Dir(p), ".agentum-"+uuid.NewString())
	f, e := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer root.Remove(tmp)
	_, e = f.WriteString(content)
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	if e = root.Chmod(tmp, mode); e != nil {
		return e
	}
	if !matches(root, p, from) {
		return foundation.ErrSource
	}
	if _, exists := from[p]; !exists {
		return root.Link(tmp, p)
	}
	return root.Rename(tmp, p)
}

// Sources and stage outputs form an immutable before/after pair in the job journal.
func (c *Controller) writePatch(j *Job, undo bool) error {
	if !undo && !c.developmentAllowed() || !j.AutoApply || j.Spec.Pipeline != "maintenance" || j.Development == nil || !j.Development.passed() || j.Spec.RunOnly || j.backgroundBlender() {
		return denied
	}
	if !undo && (!sourceMatches(c.root, *j) || !maps.Equal(j.VerifiedBase, projectBase(c.root, nil)) || checkChanges(*j, nil) != nil) {
		return foundation.ErrSource
	}
	before, after := originals(*j), candidateChanges(*j)
	names := exportNames(after)
	if len(names) == 0 {
		return conflict
	}
	if undo {
		before, after = after, before
	}
	root, err := os.OpenRoot(c.root)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, p := range names {
		if !matches(root, p, before) {
			return foundation.ErrSource
		}
	}
	for i, p := range names {
		if err = replace(root, p, before, after); err != nil {
			for k := i - 1; k >= 0; k-- {
				err = errors.Join(err, replace(root, names[k], after, before))
			}
			return err
		}
	}
	if undo {
		j.RolledBack = true
	} else {
		j.Applied = true
		j.State = "completed"
		j.Stage = "released"
	}
	return nil
}
