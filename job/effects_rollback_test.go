package job

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

// Rolling back past the ledger would let a late retry repeat a call.
func TestRollbackKeepsEffects(t *testing.T) {
	t.Parallel()
	const beforeEffects = 20
	t.Run("PostgreSQL", func(t *testing.T) {
		db := testdb.Postgres(t, Migrations())
		r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
		// The call is written, but not yet committed, when the rollback looks.
		tx, err := db.Begin(t.Context())
		check(t, err)
		defer testdb.RollbackContext(t.Context(), t, tx)
		_, err = tx.Exec(t.Context(), "INSERT INTO grail_jobs.effects(key,attempt,queue,finished_at) VALUES('charge','a','mail',now())")
		check(t, err)
		done := make(chan error, 1)
		go func() { done <- r.To(t.Context(), beforeEffects) }()
		for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
			select {
			case early := <-done:
				t.Fatal("the rollback didn't wait:", early)
			default:
			}
			check(t, db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_locks WHERE relation='grail_jobs.effects'::regclass AND NOT granted)").Scan(&waiting))
		}
		check(t, tx.Commit(t.Context()))
		if refused := <-done; refused == nil || !strings.Contains(refused.Error(), "Archive the calls") {
			t.Error(refused)
		}
		var key string
		check(t, db.QueryRow(t.Context(), "SELECT key FROM grail_jobs.effects").Scan(&key))
		_, err = db.Exec(t.Context(), "DELETE FROM grail_jobs.effects")
		check(t, err)
		check(t, r.To(t.Context(), beforeEffects))
	})
	t.Run("SQLite", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "jobs.db")
		r := migrate.Runner{SQLitePath: file, Sources: []fs.FS{SQLiteMigrations()}}
		check(t, r.Migrate(t.Context()))
		db, err := sql.Open("sqlite", file+"?_txlock=immediate")
		check(t, err)
		defer testcases.Close(t, db)
		_, err = db.ExecContext(t.Context(), "INSERT INTO grail_jobs_effects(key,attempt,queue) VALUES('charge','a','mail')")
		check(t, err)
		if refused := r.To(t.Context(), beforeEffects); refused == nil || !strings.Contains(refused.Error(), "archive_grail_jobs_effects_first") {
			t.Error(refused)
		}
		var key string
		check(t, db.QueryRowContext(t.Context(), "SELECT key FROM grail_jobs_effects").Scan(&key))
		_, err = db.ExecContext(t.Context(), "DELETE FROM grail_jobs_effects")
		check(t, err)
		check(t, r.To(t.Context(), beforeEffects))
	})
}
