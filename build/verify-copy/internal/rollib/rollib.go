// Package rollib holds the role library: the catalog of every role the user
// has ever created, kept apart from the roles that are currently in the chat.
// The chat's roles live in the role file and can be removed from it; the
// library remembers them, so a role taken out of the chat can be added back
// from the catalog instead of being recreated by hand. The library is filled
// automatically — every save of the chat roles upserts them here — and seeded
// once from the role file so the roles that already exist join the catalog.
// It shares the role file's format, so a role is the same value in both.
package rollib

import (
	"os"
	"strings"

	"agentum/internal/roles"
)

// FileName is the name of the library file, next to the role file.
const FileName = "role-library.json"

// Load reads the library. A missing file is an empty catalog — the library is
// created on the first save or seed, never required to exist. A broken or
// foreign-version file is an error, never a silent reset.
func Load(path string) (roles.Doc, error) {
	return roles.Load(path)
}

// Save writes the library atomically, in the role file's format.
func Save(path string, doc roles.Doc) error {
	return roles.Save(path, doc)
}

// Exists reports whether the library file is already on disk.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Upsert merges the given roles into the library by name: a role whose name is
// already in the catalog is replaced with the new value, a new name is
// appended, and the order of the existing entries is kept. The main flag is
// dropped — being main is a property of the chat, not of a catalog entry — and
// a role without a name is skipped. The library is written even when nothing
// changed, so the first call creates the file.
func Upsert(path string, add []roles.Role) error {
	doc, err := roles.Load(path)
	if err != nil {
		return err
	}
	for _, role := range add {
		role.Name = strings.TrimSpace(role.Name)
		role.Main = false
		if role.Name == "" {
			continue
		}
		found := false
		for i := range doc.Roles {
			if doc.Roles[i].Name == role.Name {
				doc.Roles[i] = role
				found = true
				break
			}
		}
		if !found {
			doc.Roles = append(doc.Roles, role)
		}
	}
	return roles.Save(path, doc)
}

// Seed fills the library from the role file the first time it is needed: when
// the library file does not exist yet, the roles of the source file are copied
// into it (without the main flag), so the roles that already exist join the
// catalog. An existing library is never touched, and an empty or missing
// source simply creates an empty catalog.
func Seed(path, source string) error {
	if Exists(path) {
		return nil
	}
	doc, err := roles.Load(source)
	if err != nil {
		return err
	}
	for i := range doc.Roles {
		doc.Roles[i].Main = false
	}
	return roles.Save(path, doc)
}
