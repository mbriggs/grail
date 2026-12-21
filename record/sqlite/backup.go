package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// Backup writes a consistent copy of the main database, including committed
// WAL changes, to a new file in a private directory. It returns an error
// matching os.ErrExist if the destination or its SQLite sidecars exist.
// Keep the destination unused until Backup returns. Hard links are required.
// A temporary file cleanup error can follow successful publication.
// SQLite's VACUUM INTO can renumber implicit rowids. Use explicit INTEGER
// PRIMARY KEY columns for durable row identities.
func Backup(ctx context.Context, db record.DB, path string) (failure error) {
	pool, err := UnwrapPool(db)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err = checkBackupPath(target); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(target), ".grail-backup-*")
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, os.Remove(file.Name())) }()
	if err := file.Close(); err != nil {
		return err
	}
	if _, err := pool.ExecContext(ctx, "VACUUM main INTO ?", file.Name()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A large copy can take minutes. Check again just before publication.
	if err := checkBackupPath(target); err != nil {
		return err
	}
	return os.Link(file.Name(), target)
}

// SQLite can replay a previous database's WAL over a newly published copy.
// Never remove a sidecar. It may hold the only copy of committed data.
func checkBackupPath(target string) error {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		path := target + suffix
		if _, err := os.Lstat(path); err == nil {
			return &os.PathError{Op: "backup", Path: path, Err: os.ErrExist}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
