package boot

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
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
	return sqlite.OpenWithBackgroundCheckpoints(startup, dbPath)
}
