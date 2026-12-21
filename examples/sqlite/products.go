// Package sqlite exercises Stockroom's product rules on a local SQLite file.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"path/filepath"

	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

//go:embed db/migrate/*.sql
var migrations embed.FS

func Open(ctx context.Context, path string) (*sql.DB, error) {
	return openFile(ctx, path, migrations)
}

func openFile(ctx context.Context, path string, scripts fs.FS) (*sql.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{scripts}}
	if err := runner.Migrate(ctx); err != nil {
		return nil, err
	}
	return sqlite.OpenPool(ctx, path)
}
