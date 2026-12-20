package main

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
)

// Keep source reads and replacements relative to the directory that was opened.
// A directory change during formatting must not redirect writes outside the tree.
func readSource(dir, name string) (data []byte, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer closeResource(root, &err)
	return root.ReadFile(name)
}

func replaceFile(root *os.Root, name string, data []byte, mode os.FileMode) (err error) {
	dir, err := root.OpenRoot(filepath.Dir(name))
	if err != nil {
		return err
	}
	defer closeResource(dir, &err)
	tmp := ".grail-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	closeResource(f, &err)
	if err == nil {
		err = dir.Rename(tmp, filepath.Base(name))
	}
	if err != nil {
		return errors.Join(err, dir.Remove(tmp))
	}
	return nil
}
