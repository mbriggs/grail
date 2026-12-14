package job

import (
	"context"
	"io/fs"
	"testing"

	"grail/internal/testdb"
	"grail/migrate"
)

// The earliest timestamp only proves that a queue might have work.
// A worker still chooses the highest priority unlocked job.
func TestPollDueUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t)
	r := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	check(t, r.To(ctx, 26))
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,priority,available_at) VALUES
 ('mail','1',0,now()-interval '1 day'),
 ('mail','2',-1,now()),
 ('mail','3',-2,now()-interval '2 days'),
 ('mail','4',-3,now()+interval '1 day')`)
	check(t, err)
	for _, version := range []migrate.Version{27, 26, 27} {
		check(t, r.To(ctx, version))
		func() {
			lock, err := db.Begin(ctx)
			check(t, err)
			defer lock.Rollback(context.Background())
			_, err = lock.Exec(ctx, "SELECT id FROM grail_jobs.pending WHERE priority=-2 FOR UPDATE")
			check(t, err)
			tx, err := db.Begin(ctx)
			check(t, err)
			defer tx.Rollback(context.Background())
			_, err = tx.Exec(ctx, "SET LOCAL statement_timeout='3s'")
			check(t, err)
			for _, want := range []int{2, 1} {
				var got int
				check(t, tx.QueryRow(ctx, "SELECT body FROM grail_jobs.poll('mail','worker',interval '1 hour',10)").Scan(&got))
				if got != want {
					t.Fatalf("migration %d: got %d, want %d", version, got, want)
				}
			}
		}()
	}
}
