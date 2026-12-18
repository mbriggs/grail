package sqlite

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
)

// Backup writes a consistent copy of the main database, including committed
// WAL changes, to a new file in a private directory. Use a fresh path with
// no WAL or journal sidecars. The filesystem must support hard links.
// SQLite's VACUUM INTO can renumber implicit rowids. Use explicit INTEGER
// PRIMARY KEY columns for durable row identities.
func Backup(ctx context.Context, db *sql.DB, path string) error {
	target, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(target), ".grail-backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Close(); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "VACUUM main INTO ?", file.Name()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Link(file.Name(), target)
}
