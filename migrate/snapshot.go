package migrate

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/mbriggs/grail/internal/sourcefile"
)

// Both engines publish through a single rename, even when pg_dump streams
// directly to the staging file.
func publishSnapshot(path string, write func(*os.File) error, equal func([]byte, []byte) bool) (result error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			result = errors.Join(result, closeErr)
		}
	}()
	return sourcefile.Publish(root, filepath.Base(path), 0644, write, equal)
}
