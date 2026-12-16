package boot

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"database/sql"
	_ "modernc.org/sqlite"
	"net/url"
	"path/filepath"

	"github.com/mbriggs/grail/migrate"
)

// Database checks the application schema at startup. The caller closes the pool.
func Database(ctx context.Context) (*sql.DB, error) {
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	file := os.Getenv("GRAIL_SQLITE_PATH")
	if file == "" {
		file = "db/development.sqlite3"
	}
	dbPath, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return nil, errors.New("check GRAIL_SQLITE_PATH or run bin/grail db:prepare")
	}
	runner := migrate.Runner{SQLitePath: dbPath, Sources: []fs.FS{os.DirFS("db/migrate")}}
	if err := runner.Check(startup); err != nil {
		return nil, err
	}
	options := url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(WAL)"}, "_txlock": {"immediate"}}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(dbPath), RawQuery: options.Encode()}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(startup); err != nil {
		db.Close()
		return nil, err
	}

	return db, nil
}
