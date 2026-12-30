// Package durable writes files that survive a crash and a full disk: a file holds either its old
// contents or the new ones, never a part of them.
package durable

import (
	"os"
	"path/filepath"
	"strings"
)

// WriteFile replaces path with data, creating its directory when it is missing. Writes of one path
// must not overlap: each removes what a killed one has left behind.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := MkdirAll(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	temp := "." + filepath.Base(path) + ".tmp-"
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), temp) {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	f, err := os.CreateTemp(dir, temp+"*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(perm)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	d, err := os.Open(dir) // before the rename, so that only the sync can fail after it
	if err != nil {
		return err
	}
	defer d.Close()
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return d.Sync()
}

// MkdirAll creates dir like os.MkdirAll and fsyncs the parent of every level it
// newly creates, so the new directory entries survive a crash (a per-file fsync is
// not enough if the directory entry itself was never flushed).
func MkdirAll(dir string) error {
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		return nil
	}
	var missing []string
	for d := dir; ; {
		if _, err := os.Stat(d); err == nil {
			break
		}
		missing = append(missing, d)
		if parent := filepath.Dir(d); parent != d {
			d = parent
		} else {
			break
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for _, d := range missing {
		if err := SyncDir(filepath.Dir(d)); err != nil {
			return err
		}
	}
	return nil
}

// SyncDir makes the entries of dir durable.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
