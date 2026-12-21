package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestCollect(t *testing.T) {
	db := open(t)
	handle := sqlite.Wrap(db)
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	decode := record.RowTo[int]
	const query = "SELECT ? UNION ALL SELECT 2"
	got, err := sqlite.Snapshot(ctx, db, func(tx sqlite.DB) ([]int, error) {
		return record.Collect(ctx, sqlite.Wrap(tx), query, []any{3}, decode)
	})
	if err != nil || !slices.Equal(got, []int{3, 2}) {
		t.Fatal(got, err)
	}
	empty, err := record.Collect(ctx, handle, "SELECT 1 WHERE 0", nil, decode)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
	for _, bad := range []string{
		"SELECT missing", "SELECT 1 UNION ALL SELECT 'oops'", "SELECT 1,2", "SELECT NULL",
		"SELECT 1 UNION ALL SELECT abs(-9223372036854775808)",
	} {
		if partial, collectErr := record.Collect(ctx, handle, bad, nil, decode); collectErr == nil || partial != nil {
			t.Fatal(bad, partial, collectErr)
		}
	}
	stop := errors.New("invalid price")
	got, err = record.Collect(ctx, handle, query, []any{1}, func(row record.Scanner) (int, error) {
		return 0, stop
	})
	if !errors.Is(err, stop) || got != nil || db.Stats().InUse != 0 {
		t.Fatal(got, err, db.Stats())
	}
	if _, err := record.Collect[int](ctx, handle, query, nil, nil); err == nil {
		t.Fatal("accepted nil decoder")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := record.Collect(canceled, handle, "SELECT 1", nil, decode); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRowTo(t *testing.T) {
	db := open(t)
	handle := sqlite.Wrap(db)
	ctx := t.Context()
	names, err := record.Collect(ctx, handle, "SELECT NULL UNION ALL SELECT 'Ada'", nil, record.RowTo[*string])
	if err != nil || len(names) != 2 || names[0] != nil || names[1] == nil || *names[1] != "Ada" {
		t.Fatal(names, err)
	}
	const blobs = "SELECT x'01' UNION ALL SELECT x'02'"
	got, err := record.Collect(ctx, handle, blobs, nil, record.RowTo[[]byte])
	if err != nil || len(got) != 2 || !slices.Equal(got[0], []byte{1}) || !slices.Equal(got[1], []byte{2}) {
		t.Fatal(got, err)
	}
	if _, err := record.Collect(ctx, handle, blobs, nil, record.RowTo[sql.RawBytes]); err == nil {
		t.Fatal("accepted borrowed bytes")
	}
	if _, err := record.Collect(ctx, handle, blobs, nil, record.RowTo[*sql.RawBytes]); err == nil {
		t.Fatal("accepted nullable borrowed bytes")
	}
}

func TestVisitRows(t *testing.T) {
	db := open(t)
	handle := sqlite.Wrap(db)
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	var seen []int
	var n int
	visit := func(row record.Scanner) error {
		if scanErr := row.Scan(&n); scanErr != nil {
			return scanErr
		}
		seen = append(seen, n)
		return nil
	}
	const query = "SELECT ? UNION ALL SELECT 2"
	err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		return record.VisitRows(ctx, tx, query, []any{3}, visit)
	})
	if err != nil || !slices.Equal(seen, []int{3, 2}) {
		t.Fatal(seen, err)
	}
	for _, bad := range []string{
		"SELECT 1 UNION ALL SELECT abs(-9223372036854775808)",
		"SELECT 1 UNION ALL SELECT 'oops'",
	} {
		seen = nil
		err = record.VisitRows(ctx, handle, bad, nil, visit)
		if err == nil || !slices.Equal(seen, []int{1}) || db.Stats().InUse != 0 {
			t.Fatal(bad, seen, err, db.Stats())
		}
	}
	stop := errors.New("stop")
	err = record.VisitRows(ctx, handle, query, []any{4}, func(row record.Scanner) error {
		if scanErr := row.Scan(&n); scanErr != nil {
			return scanErr
		}
		return stop
	})
	if !errors.Is(err, stop) || n != 4 || db.Stats().InUse != 0 {
		t.Fatal(n, err, db.Stats())
	}
	if err := record.VisitRows(ctx, handle, "SELECT 1", nil, nil); err == nil {
		t.Fatal("accepted nil visitor")
	}
}

func TestSnapshotRejectsWritesAndReleasesReadOnlyConnection(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, "CREATE TABLE snapshot_write (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	_, err := sqlite.Snapshot(ctx, db, func(tx sqlite.DB) (int, error) {
		_, err := tx.(*sqlite.Tx).ExecContext(ctx, "INSERT INTO snapshot_write VALUES (1)")
		return 0, err
	})
	if err == nil {
		t.Fatal("snapshot allowed write")
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO snapshot_write VALUES (2)"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM snapshot_write").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestSnapshotPreservesExistingReadOnlyPolicy(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
		t.Fatal(err)
	}
	_, err := sqlite.Snapshot(ctx, db, func(tx sqlite.DB) (int, error) {
		values, err := record.Collect(ctx, sqlite.Wrap(tx), "SELECT 42", nil, record.RowTo[int])
		if err != nil {
			return 0, err
		}
		return values[0], nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var policy int
	if err := db.QueryRowContext(ctx, "PRAGMA query_only").Scan(&policy); err != nil || policy != 1 {
		t.Fatal(policy, err)
	}
}
