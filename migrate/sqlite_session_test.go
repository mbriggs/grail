package migrate

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestSQLiteStartupLockPolicy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Runner{SQLitePath: filepath.Join(t.TempDir(), "app.sqlite3")}
	// A server and worker can both read the schema while SQLite recovers
	// a WAL. Only writers should fail immediately on a competing writer.
	for _, readOnly := range []bool{false, true, true, false} {
		want := 0
		if readOnly {
			want = 5000
		}
		err := r.sqliteSession(ctx, readOnly, func(c *sql.Conn) error {
			var ms int
			if err := c.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&ms); err != nil {
				return err
			}
			if ms != want {
				t.Errorf("readOnly=%t busy timeout %d ms, want %d", readOnly, ms, want)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
