// Package sourcefile publishes generated sources and schema snapshots.
package sourcefile

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Publish stages a complete file next to its destination. The existing file
// stays in place until write, chmod, sync and close all succeed. An optional
// comparison can keep the old file when regenerated contents are equivalent.
func Publish(root *os.Root, name string, mode os.FileMode, write func(*os.File) error, equal func(old, next []byte) bool) (result error) {
	dir, err := root.OpenRoot(filepath.Dir(name))
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := dir.Close(); closeErr != nil {
			result = errors.Join(result, closeErr)
		}
	}()
	tmp := ".grail-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			if removeErr := dir.Remove(tmp); removeErr != nil {
				result = errors.Join(result, removeErr)
			}
		}
	}()
	if err = stage(f, mode, write); err != nil {
		return err
	}
	target := filepath.Base(name)
	if equal != nil {
		same, compareErr := unchanged(dir, target, tmp, equal)
		if compareErr != nil || same {
			return compareErr
		}
	}
	if err = dir.Rename(tmp, target); err != nil {
		return err
	}
	published = true
	return nil
}

func stage(f *os.File, mode os.FileMode, write func(*os.File) error) (result error) {
	defer func() {
		if err := f.Close(); err != nil {
			result = errors.Join(result, err)
		}
	}()
	if err := write(f); err != nil {
		return err
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	return f.Sync()
}

func unchanged(dir *os.Root, target, tmp string, equal func([]byte, []byte) bool) (bool, error) {
	old, err := dir.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	next, err := dir.ReadFile(tmp)
	if err != nil {
		return false, err
	}
	return equal(old, next), nil
}
