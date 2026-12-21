package migrate_test

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

func TestPostgresMigrationCrash(t *testing.T) {
	if url := os.Getenv("GRAIL_KILL_POSTGRES_MIGRATION"); url != "" {
		r := migrate.Runner{Connect: migratepg.Connect, URL: url, Environment: "test"}
		if os.Getenv("GRAIL_STOP_MIGRATION_AT") == "inside" {
			stopInsideMigration(t, r)
			return
		}
		crashMigration(t, r, "")
		return
	}
	for _, phase := range []string{"inside", "committed"} {
		t.Run(phase, func(t *testing.T) {
			url, conn := database(t)
			must(t, testcases.KillChild(t.Context(), "TestPostgresMigrationCrash",
				"GRAIL_KILL_POSTGRES_MIGRATION="+url, "GRAIL_STOP_MIGRATION_AT="+phase))
			// The child is dead, but PostgreSQL can still be unwinding its
			// sessions. Require the migration lock to clear in this private DB.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			for {
				var clear bool
				must(t, conn.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM pg_locks
                    WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&clear))
				if clear {
					break
				}
				time.Sleep(time.Millisecond)
			}
			verifyMigrationRestart(t, migrate.Runner{Connect: migratepg.Connect, URL: url, Environment: "test"}, phase, func(dest ...any) error {
				return conn.QueryRow(t.Context(), restartState).Scan(dest...)
			})
		})
	}
}

// Observe the migration connection waiting on the second statement, after
// the INSERT has executed. Sleeping for a guessed startup time would let a
// slow runner die before the transaction starts.
func stopInsideMigration(t *testing.T, r migrate.Runner) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	observer, err := pgx.Connect(ctx, r.URL)
	must(t, err)
	defer testcases.CloseContext(t, observer)
	_, err = observer.Exec(ctx, "SELECT pg_advisory_lock(7589, 42)")
	must(t, err)
	r.Sources = restartSources("SELECT pg_advisory_xact_lock(7589, 42);")
	r.Progress = io.Discard
	done := make(chan error, 1)
	go func() { done <- r.Migrate(ctx) }()
	for {
		var waiting bool
		must(t, observer.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks
            WHERE locktype = 'advisory' AND NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting))
		if waiting {
			t.Fatal(testcases.AwaitKill(ctx))
		}
		select {
		case err := <-done:
			t.Fatalf("migration returned before checkpoint: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
}
