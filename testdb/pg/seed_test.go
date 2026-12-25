package pgtest_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/testdb/pg"
)

func TestSeed(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	db := pg.Wrap(pgtest.Fresh(t, raw))
	testdb.Run(t, db, `CREATE SCHEMA depot;
CREATE TABLE shelves (id int PRIMARY KEY, created_at timestamp NOT NULL, updated_at timestamptz NOT NULL);
CREATE TABLE depot."Boxes" (id int PRIMARY KEY, shelf_id int NOT NULL REFERENCES shelves DEFERRABLE INITIALLY DEFERRED, created_at timestamptz NOT NULL);
CREATE TABLE notes (id int, created_at timestamptz)`)
	pgtest.Seed(t, db, `INSERT INTO depot."Boxes"(id, shelf_id) VALUES (1, 1);
insert into shelves(id) values (1), (2);
INSERT INTO shelves VALUES (3, '2001-02-03', '2001-02-03'); INSERT INTO notes(id) VALUES (1)`)
	for _, sql := range []string{"SELECT created_at FROM shelves WHERE id=1", "SELECT updated_at FROM shelves WHERE id=2", `SELECT created_at FROM depot."Boxes"`} {
		if age := time.Since(testdb.Read[time.Time](t, db, sql)).Abs(); age > 5*time.Minute {
			t.Error(sql, age)
		}
	}
	if at := testdb.Read[time.Time](t, db, "SELECT created_at FROM shelves WHERE id=3"); at.Year() != 2001 {
		t.Error("replaced a time that the SQL gave", at)
	}
	if at := testdb.Read[*time.Time](t, db, "SELECT created_at FROM notes"); at != nil {
		t.Error("filled in an optional time", at)
	}
	pgtest.Seed(t, db, "UPDATE notes SET id=$1", 5)
	if got := why(t, func(tb testing.TB) {
		pgtest.Seed(tb, db, "INSERT INTO shelves(id) VALUES (9); INSERT INTO nowhere(id) VALUES (1)")
	}); !strings.Contains(got, "nowhere") {
		t.Error(got)
	}
	// Neither a seed nor a failed one leaves a default behind.
	if _, err := db.Exec(t.Context(), "INSERT INTO shelves(id) VALUES (4)"); err == nil || !strings.Contains(err.Error(), "created_at") {
		t.Error("hid SQL that forgets its times", err)
	}
}
