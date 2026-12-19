package boot

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

// Database checks the application schema at startup. The caller closes the pool.
func Database(ctx context.Context) (*sql.DB, error) {
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	file := cmp.Or(os.Getenv("GRAIL_SQLITE_PATH"), "db/development.sqlite3")
	dbPath, err := migrate.CheckedSQLitePath(startup, file, database.Migrations)
	if err != nil {
		return nil, err
	}
	db, err := sqlite.OpenWithBackgroundCheckpoints(startup, dbPath)
	if err != nil {
		return nil, err
	}
	if err := database.EnsureMessageCounts(startup, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}
