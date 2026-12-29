package job

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

// The earliest timestamp only proves that a queue might have work.
// A worker still chooses the highest priority unlocked job.
func TestPollDueUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,priority,available_at) VALUES
 ('mail','1',0,now()-interval '1 day'),
 ('mail','2',-1,now()),
 ('mail','3',-2,now()-interval '2 days'),
 ('mail','4',-3,now()+interval '1 day')`)
	check(t, err)
	upgradeCycle(t, db, func() {
		lock, err := db.Begin(ctx)
		check(t, err)
		defer testdb.RollbackContext(ctx, t, lock)
		_, err = lock.Exec(ctx, "SELECT id FROM grail_jobs.pending WHERE priority=-2 FOR UPDATE")
		check(t, err)
		tx, err := db.Begin(ctx)
		check(t, err)
		defer testdb.RollbackContext(ctx, t, tx)
		_, err = tx.Exec(ctx, "SET LOCAL statement_timeout='3s'")
		check(t, err)
		for _, want := range []int{2, 1} {
			var got int
			check(t, tx.QueryRow(ctx, "SELECT body FROM grail_jobs.poll('mail','worker',interval '1 hour',10)").Scan(&got))
			if got != want {
				t.Fatalf("got %d, want %d", got, want)
			}
		}
	})
}

// Exercise a change in the pending row type, including cached statements
// and work admitted before the change. Use the same pool throughout.
func upgradeCycle(t *testing.T, db *pgxpool.Pool, verify func()) {
	t.Helper()
	ctx := t.Context()
	next := fstest.MapFS{"999_extend_pending.sql": {Data: []byte(`ALTER TABLE grail_jobs.pending ADD COLUMN dispatch_note text;
---- create above / drop below ----
ALTER TABLE grail_jobs.pending DROP COLUMN dispatch_note;`)}}
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations(), next}}
	for range 2 {
		check(t, r.Migrate(ctx))
		if verify != nil {
			verify()
		}
		check(t, r.Rollback(ctx, 1))
		if verify != nil {
			verify()
		}
	}
}

func refuseUninstall(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	if err := r.To(t.Context(), 0); err == nil || !strings.Contains(err.Error(), "Drain and archive job data") {
		t.Fatalf("expected nonempty schema protection, got %v", err)
	}
	check(t, r.Migrate(t.Context())) // The refusal kept the jobs, but newer migrations are already undone.
}

func TestJobBaseline(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	files, err := r.Status(ctx)
	check(t, err)
	names := []string{"job_baseline", "capacity", "reservations", "expiry", "shrink", "task_success", "task_registered", "effects", "start_within", "rates", "conflicts", "waited", "turns"}
	if len(files) != len(names) {
		t.Fatal(files)
	}
	for i, name := range names {
		if files[i].Name != name || !files[i].Applied {
			t.Fatal(files)
		}
	}
	// An application object outside the package must never be dropped by cascade.
	_, err = db.Exec(ctx, "CREATE VIEW public.work AS SELECT id FROM grail_jobs.pending")
	check(t, err)
	if toErr := r.To(ctx, 0); toErr == nil || !strings.Contains(toErr.Error(), "2BP01") {
		t.Fatalf("expected blocked uninstall, got %v", toErr)
	}
	_, err = db.Exec(ctx, "SELECT * FROM public.work; DROP VIEW public.work")
	check(t, err)
	check(t, r.To(ctx, 0))
	var absent bool
	check(t, db.QueryRow(ctx, "SELECT to_regnamespace('grail_jobs') IS NULL").Scan(&absent))
	if !absent {
		t.Fatal("rollback left the job schema")
	}
	check(t, r.Migrate(ctx))
	var legacy []string
	check(t, db.QueryRow(ctx, `SELECT array_agg(proname::text) FROM pg_proc
 WHERE pronamespace='grail_jobs'::regnamespace AND
 (proname ~ '_v[0-9]+$' OR (prorettype='trigger'::regtype AND
 NOT EXISTS (SELECT FROM pg_trigger WHERE tgfoid=pg_proc.oid)))`).Scan(&legacy))
	if len(legacy) != 0 {
		t.Fatal(legacy)
	}
}
