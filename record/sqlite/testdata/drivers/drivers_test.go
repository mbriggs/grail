package drivers_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	sqlite3 "github.com/ncruces/go-sqlite3"
	_ "github.com/ncruces/go-sqlite3/driver"
	modernc "modernc.org/sqlite"
)

func TestDriversModernc(t *testing.T) { checkDriver(t, "sqlite") }

func TestDriversNcruces(t *testing.T) { checkDriver(t, "sqlite3") }

type label struct{}

func labels(table string) record.Table[label] {
	return record.NewTable(record.Definition[label]{Dialect: arel.SQLite, Name: table, Keys: []string{"label"}})
}

const labelColumn = model.Field[label, string]("label")

func checkConstraints(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	db.SetMaxOpenConns(1)
	defer db.SetMaxOpenConns(2)
	for _, stmt := range []string{"PRAGMA foreign_keys=ON", "CREATE TABLE labels(label TEXT UNIQUE, entry INTEGER REFERENCES entries(id) DEFERRABLE INITIALLY DEFERRED)", "INSERT INTO labels(label) VALUES ('a')"} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.ExecContext(ctx, "INSERT INTO labels(label) VALUES ('a')")
	if !labels("labels").IsUniqueConflict(err, labelColumn) || labels("other").IsUniqueConflict(err, labelColumn) || labels("labels").IsUniqueConflict(errors.Join(err, errors.New("other")), labelColumn) {
		t.Errorf("unique conflict: %v", err)
	}
	for _, stmt := range []string{
		"CREATE TABLE codes(label TEXT PRIMARY KEY) WITHOUT ROWID",
		"INSERT INTO codes VALUES ('a')",
		"CREATE TRIGGER reject BEFORE INSERT ON labels WHEN new.label='blocked' BEGIN SELECT RAISE(ABORT,'UNIQUE constraint failed: labels.label'); END",
	} {
		if _, execErr := db.ExecContext(ctx, stmt); execErr != nil {
			t.Fatal(execErr)
		}
	}
	for table, stmt := range map[string]string{"codes": "INSERT INTO codes VALUES ('a')", "labels": "INSERT INTO labels(label) VALUES ('blocked')"} {
		if _, execErr := db.ExecContext(ctx, stmt); execErr == nil || labels(table).IsUniqueConflict(execErr, labelColumn) {
			t.Errorf("misclassified %s: %v", table, execErr)
		}
	}
	rolled := false
	err = sqlite.Wrap(db).Transaction(ctx, func(scope record.Tx) error {
		tx := scope.(*sqlite.Tx)
		if hookErr := tx.AfterRollback(func() { rolled = true }); hookErr != nil {
			return hookErr
		}
		_, insertErr := tx.ExecContext(ctx, "INSERT INTO labels(entry) VALUES (99)")
		return insertErr
	})
	if err == nil || !rolled {
		t.Errorf("deferred rollback = %t: %v", rolled, err)
	}
}

func checkDriver(t *testing.T, driver string) {
	t.Helper()
	db, err := sql.Open(driver, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(2)
	ctx := t.Context()
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journal); err != nil || journal != "wal" {
		t.Fatal(journal, err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE entries(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	type entry struct{ ID int64 }
	entries := record.NewTable(record.Definition[entry]{
		Dialect: arel.SQLite, Name: "entries", Columns: []string{"id"},
		Dest: func(e *entry) []any { return []any{&e.ID} },
	}).Collection
	rollback := errors.New("discard inner insert")
	err = sqlite.Wrap(db).Transaction(ctx, func(scope record.Tx) error {
		tx := scope.(*sqlite.Tx)
		if _, err := tx.ExecContext(ctx, "INSERT INTO entries VALUES (1)"); err != nil {
			return err
		}
		innerErr := tx.Transaction(ctx, func(child record.Tx) error {
			inner := child.(*sqlite.Tx)
			if _, err := inner.ExecContext(ctx, "INSERT INTO entries VALUES (2)"); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(innerErr, rollback) {
			return errors.New("savepoint did not propagate rollback")
		}
		// A second reader should see the last committed snapshot.
		rows, err := entries.All(ctx, sqlite.Wrap(db))
		if err != nil {
			return err
		}
		if len(rows) != 0 {
			return errors.New("reader observed uncommitted rows")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := entries.All(ctx, sqlite.Wrap(db))
	if err != nil || len(rows) != 1 || rows[0].ID != 1 {
		t.Fatal(rows, err)
	}
	checkContention(t, db)
	checkConstraints(t, db)
}

func sqliteCode(err error, code sqlite3.ErrorCode) bool {
	if native, ok := errors.AsType[*modernc.Error](err); ok {
		return native.Code()&0xff == int(code)
	}
	return errors.Is(err, code)
}

// Keep one connection outside the managed transaction. A zero busy timeout
// makes lock ownership, rather than a sleep or the order of goroutines, the
// condition that determines which writer succeeds.
func checkContention(t *testing.T, db *sql.DB) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	other, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := other.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := other.ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatal(err)
	}
	err = sqlite.Wrap(db).Transaction(ctx, func(scope record.Tx) error {
		tx := scope.(*sqlite.Tx)
		if _, err := tx.ExecContext(ctx, "INSERT INTO entries VALUES (2)"); err != nil {
			return err
		}
		if _, err := other.ExecContext(ctx, "INSERT INTO entries VALUES (3)"); !sqliteCode(err, sqlite3.BUSY) {
			return fmt.Errorf("second writer expected SQLITE_BUSY, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := func(busy int) error {
		var got, frames, copied int
		err := other.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&got, &frames, &copied)
		if err != nil {
			return err
		}
		if got != busy || (busy == 1 && frames <= copied) || (busy == 0 && (frames != 0 || copied != 0)) {
			return fmt.Errorf("checkpoint busy=%d frames=%d copied=%d, expected busy=%d", got, frames, copied, busy)
		}
		return nil
	}
	_, err = sqlite.Snapshot(ctx, sqlite.Wrap(db), func(snapshot record.DB) (int, error) {
		if err := count(ctx, snapshot, 2); err != nil {
			return 0, err
		}
		if err := writeThroughQuery(ctx, snapshot); !sqliteCode(err, sqlite3.READONLY) {
			return 0, fmt.Errorf("snapshot expected SQLITE_READONLY, got %v", err)
		}
		if _, err := other.ExecContext(ctx, "INSERT INTO entries VALUES (3)"); err != nil {
			return 0, err
		}
		if err := count(ctx, snapshot, 2); err != nil {
			return 0, err
		}
		return 0, checkpoint(1)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := checkpoint(0); err != nil {
		t.Fatal(err)
	}
	// There is only one available connection. It must have left query_only.
	if _, err := db.ExecContext(ctx, "INSERT INTO entries VALUES (4)"); err != nil {
		t.Fatal(err)
	}
	if err := count(ctx, sqlite.Wrap(other), 4); err != nil {
		t.Fatal(err)
	}
}

func writeThroughQuery(ctx context.Context, db record.DB) error {
	rows, err := db.Query(ctx, "INSERT INTO entries VALUES (99) RETURNING id")
	if err != nil {
		return err
	}
	// Some drivers delay execution until Next.
	if rows.Next() {
		return errors.Join(errors.New("snapshot inserted a row"), rows.Close())
	}
	return errors.Join(rows.Err(), rows.Close())
}

func count(ctx context.Context, db record.DB, want int64) error {
	entries := record.NewTable(record.Definition[int64]{
		Dialect: arel.SQLite, Name: "entries", Columns: []string{"id"},
		Dest: func(id *int64) []any { return []any{id} },
	}).Collection
	rows, err := entries.All(ctx, db)
	if err != nil {
		return err
	}
	if int64(len(rows)) != want {
		return fmt.Errorf("reader saw %d rows, want %d", len(rows), want)
	}
	return nil
}
