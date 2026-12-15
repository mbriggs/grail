// Package sqlite exercises Stockroom's product rules on a local SQLite file.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"net/url"
	"path/filepath"

	"github.com/mbriggs/grail/migrate"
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
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	opts := url.Values{"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(WAL)"}, "_txlock": {"immediate"}}
	u.RawQuery = opts.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
