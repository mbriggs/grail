package job

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

// A clear works in pages. One that began earlier must leave a job that now stands for newer work.
func TestSQLiteClearKeepsNewerWork(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := migratedQueue(t)
	const q Queue[int] = "sync"
	wake := Options{Concurrency: Concurrency{Key: "one", OnConflict: DiscardIfWaiting}}
	mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), 1, wake))
	const generation = 1
	_, err := db.ExecContext(ctx, "INSERT INTO grail_jobs_clears(singleton,generation) VALUES(1,?)", generation)
	mustOK(t, err)
	mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), 2, wake))
	n, _, err := sqliteClearPage(ctx, db, string(q), 1<<60, 0, 100, generation, 10)
	mustOK(t, err)
	if left := queued(t, sqlite.Wrap(db)); n != 0 || left != 1 {
		t.Fatal(n, left)
	}
}

func TestSQLiteConflictMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "jobs.db")
	m := migrate.Runner{SQLitePath: path, Sources: []fs.FS{SQLiteMigrations()}}
	mustOK(t, m.Migrate(ctx))
	mustOK(t, m.Rollback(ctx, 2))
	db, err := sql.Open("sqlite", path+"?_txlock=immediate")
	mustOK(t, err)
	defer testcases.Close(t, db)
	_, err = db.ExecContext(ctx, `INSERT INTO grail_jobs_pending(queue,payload,attempts,key_digest,capacity,duration_ms,discard_conflict,available_at)
 VALUES('sync',CAST('1' AS BLOB),1,x'01',1,1000,1,1<<60),('sync',CAST('2' AS BLOB),0,x'01',1,1000,1,1<<60),('sync',CAST('3' AS BLOB),1,NULL,NULL,NULL,NULL,1<<60)`)
	mustOK(t, err)
	mustOK(t, m.Migrate(ctx))
	var kept, bare int
	mustOK(t, db.QueryRowContext(ctx, `SELECT sum(id<3 AND claimed_at IS NOT NULL AND discard_conflict=0),
 sum(id=3 AND discard_conflict IS NULL) FROM grail_jobs_pending`).Scan(&kept, &bare))
	if kept != 2 || bare != 1 {
		t.Fatal(kept, bare)
	}
}
