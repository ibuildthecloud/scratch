package main

import (
	"log"
	"os"
	"path/filepath"
	"strings"
)

// tmpPrefix names a commit's temporary file in the persist directory. One
// left by a crash is removed at load, and no client can make one.
const tmpPrefix = ".statefs-tmp-"

// writeAtomic replaces path's contents with data: a temporary file in the
// same directory, synced, then renamed over it, so a reader of the directory
// (or a crash) sees the old contents or the new, never part.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), tmpPrefix+"*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = f.Chmod(0o644)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// load fills directory d from dir on disk, recursively. Called before
// serving, so without mu.
func (fs *FS) load(d *node, dir string) error {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		name := e.Name()
		p := filepath.Join(dir, name)
		if strings.HasPrefix(name, tmpPrefix) {
			_ = os.Remove(p)
			continue
		}
		if !goodName(name) {
			log.Printf("statefs: skipping %s: bad name", p)
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		switch {
		case fi.IsDir():
			c := fs.newNode(d, name, kDir, fi.ModTime())
			if err := fs.load(c, p); err != nil {
				return err
			}
		case fi.Mode().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			c := fs.newNode(d, name, kFile, fi.ModTime())
			c.data = data
		default:
			log.Printf("statefs: skipping %s: not a file or directory", p)
		}
	}
	return nil
}
