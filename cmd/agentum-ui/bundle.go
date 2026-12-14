package main

import (
	"errors"
	"os"
	"path/filepath"
)

// Only the packaged app runs inside Contents/MacOS. The repository launcher
// and CLI retain the working directory chosen by their caller.
func prepareMacBundle() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" ||
		filepath.Ext(filepath.Dir(contents)) != ".app" {
		return nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(base, "Agentum")
	if err := initBundleData(filepath.Join(contents, "Resources"), dir); err != nil {
		return err
	}
	return os.Chdir(dir)
}

func initBundleData(resources, dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for _, name := range []string{"settings.json", "roles.json"} {
		data, err := os.ReadFile(filepath.Join(resources, name))
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, name)
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, writeErr := f.Write(data)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			os.Remove(dst)
			return err
		}
	}
	return nil
}
