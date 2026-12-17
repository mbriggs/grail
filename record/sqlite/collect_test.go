package sqlite_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
)

func TestCollect(t *testing.T) {
	db := open(t)
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	decode := func(row sqlite.Row) (int, error) {
		var n int
		err := row.Scan(&n)
		return n, err
	}
	const query = "SELECT ? UNION ALL SELECT 2"
	got, err := sqlite.Snapshot(ctx, db, func(tx sqlite.DB) ([]int, error) {
		return sqlite.Collect(ctx, tx, query, []any{3}, decode)
	})
	if err != nil || !slices.Equal(got, []int{3, 2}) {
		t.Fatal(got, err)
	}
	empty, err := sqlite.Collect(ctx, db, "SELECT 1 WHERE 0", nil, decode)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
	for _, bad := range []string{
		"SELECT missing", "SELECT 1 UNION ALL SELECT 'oops'",
		"SELECT 1 UNION ALL SELECT abs(-9223372036854775808)",
	} {
		if got, err := sqlite.Collect(ctx, db, bad, nil, decode); err == nil || got != nil {
			t.Fatal(bad, got, err)
		}
	}
	stop := errors.New("invalid price")
	got, err = sqlite.Collect(ctx, db, query, []any{1}, func(row sqlite.Row) (int, error) {
		return 0, stop
	})
	if !errors.Is(err, stop) || got != nil || db.Stats().InUse != 0 {
		t.Fatal(got, err, db.Stats())
	}
	if _, err := sqlite.Collect[int](ctx, db, query, nil, nil); err == nil {
		t.Fatal("accepted nil decoder")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := sqlite.Collect(canceled, db, "SELECT 1", nil, decode); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
