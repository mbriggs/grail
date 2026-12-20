// Package memory opens private, in-memory SQLite caches for tests and
// development. Importing this adapter registers the SQLite driver.
package memory

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"strings"

	"github.com/mbriggs/grail/cache"
	_ "modernc.org/sqlite"
)

// Open returns an isolated store with the same codecs, leases, expiry,
// counters and request views as a file-backed cache. Close store.DB when
// done. The database lives on its sole connection for the store's lifetime.
func Open(ctx context.Context) (cache.SQLite, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return cache.SQLite{}, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := install(ctx, db); err != nil {
		return cache.SQLite{}, errors.Join(err, db.Close())
	}
	return cache.SQLite{DB: db}, nil
}

func install(ctx context.Context, db *sql.DB) error {
	scripts := cache.SQLiteMigrations()
	names, err := fs.Glob(scripts, "*.sql")
	if err != nil {
		return err
	}
	for _, name := range names {
		script, err := fs.ReadFile(scripts, name)
		if err != nil {
			return err
		}
		up, _, ok := strings.Cut(string(script), "---- create above / drop below ----")
		if !ok {
			return errors.New("cache: missing migration separator in " + name)
		}
		if _, err = db.ExecContext(ctx, up); err != nil {
			return err
		}
	}
	return nil
}
