package sqlite_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// Your own SQL must see the same instants as generated SQL, whatever zone they are in.
func TestTimeArguments(t *testing.T) {
	ctx := t.Context()
	db := sqlite.Wrap(testdb.SQLite(t))
	_, err := db.Exec(ctx, "CREATE TABLE readings(id INTEGER PRIMARY KEY, at TIMESTAMP)")
	must(t, err)
	stored := time.Date(2026, 1, 2, 20, 0, 0, 0, time.UTC)
	newYork := time.FixedZone("", -5*60*60)
	_, err = db.Exec(ctx, "INSERT INTO readings(at) VALUES (?)", stored.In(newYork))
	must(t, err)
	var text string
	must(t, record.ScanRow(ctx, db, "SELECT CAST(at AS TEXT) FROM readings", nil, &text))
	if text != "2026-01-02 20:00:00" {
		t.Errorf("stored %q", text)
	}
	later := stored.Add(4 * time.Hour).In(newYork)
	local := stored.In(newYork)
	for name, tc := range map[string]struct {
		where string
		arg   any
		want  int
	}{
		"named, later": {"at >= :at", sql.Named("at", later), 0},
		"named, equal": {"at = :at", sql.Named("at", local), 1},
		"positional":   {"at = ?", local, 1},
		"pointer":      {"at = ?", &local, 1},
		"null time":    {"at = ?", sql.NullTime{Time: local, Valid: true}, 1},
		"generic null": {"at = ?", sql.Null[time.Time]{V: local, Valid: true}, 1},
		"no time":      {"? IS NULL", sql.NullTime{}, 1},
	} {
		var n int
		args := []any{tc.arg}
		must(t, record.ScanRow(ctx, db, "SELECT count(*) FROM readings WHERE "+tc.where, args, &n))
		if n != tc.want {
			t.Errorf("%s: %d rows, want %d", name, n, tc.want)
		}
		if args[0] != tc.arg {
			t.Errorf("%s: changed the caller's argument", name)
		}
	}
}
