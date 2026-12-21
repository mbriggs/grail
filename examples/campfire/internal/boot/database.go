// Package boot opens the Campfire database and loads application keys.
package boot

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

// Database checks the application schema at startup. The caller closes the pool.
func Database(ctx context.Context) (*sqlite.Pool, error) {
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	dbPath, err := migrate.CheckedSQLitePath(startup, os.Getenv("GRAIL_SQLITE_PATH"), os.Getenv("GRAIL_ENV"), database.Migrations)
	if err != nil {
		return nil, err
	}
	db, err := sqlite.Open(startup, dbPath, sqlite.BackgroundCheckpoints)
	if err != nil {
		return nil, err
	}
	if err := database.EnsureMessageCounts(startup, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}
