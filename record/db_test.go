package record_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

type stock struct {
	Name string
	ID   int64
}

func stockTable(d arel.Dialect) record.Table[stock] {
	return record.NewTable(record.Definition[stock]{
		Dialect: d, Name: "stock", Columns: []string{"id", "name"}, Keys: []string{"id"}, Writable: []string{"name"},
		Dest: func(row *stock) []any { return []any{&row.ID, &row.Name} },
	})
}

func TestSharedDatabase(t *testing.T) {
	ctx := t.Context()
	raw, openErr := sql.Open("sqlite", ":memory:")
	if openErr != nil {
		t.Fatal(openErr)
	}
	t.Cleanup(func() {
		if err := raw.Close(); err != nil {
			t.Error(err)
		}
	})
	raw.SetMaxOpenConns(1)
	db := sqlite.Wrap(raw)
	if _, err := db.Exec(ctx, "CREATE TABLE stock (id INTEGER PRIMARY KEY, name TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	name := arel.Column[*stock, string]("name")
	wrong := stockTable(arel.PostgreSQL)
	if _, err := wrong.Collection.All(ctx, db); !errors.Is(err, record.ErrDialectMismatch) {
		t.Fatalf("read mismatch: %v", err)
	}
	if _, err := wrong.Create(ctx, db, name.Set("unexpected")); !errors.Is(err, record.ErrDialectMismatch) {
		t.Fatalf("write mismatch: %v", err)
	}
	table := stockTable(arel.SQLite)
	var events []string
	var saved record.Tx
	abort := errors.New("cancel outer")
	result, txErr := record.Transaction(ctx, db, func(outer record.Tx) (stock, error) {
		saved = outer
		if _, err := pg.Unwrap(outer); !errors.Is(err, record.ErrDialectMismatch) {
			t.Fatalf("PG unwrap: %v", err)
		}
		if err := record.AfterRollback(outer, func() { events = append(events, "rollback") }); err != nil {
			return stock{}, err
		}
		created, err := record.Transaction(ctx, outer, func(inner record.Tx) (stock, error) {
			if _, err := sqlite.Unwrap(inner); err != nil {
				return stock{}, err
			}
			if err := inner.AfterCommit(func() { events = append(events, "commit") }); err != nil {
				return stock{}, err
			}
			return table.Create(ctx, inner, name.Set("tea"))
		})
		if err != nil {
			return stock{}, err
		}
		if created.Name != "tea" || created.ID != 1 || len(events) != 0 {
			t.Fatalf("savepoint: %+v %v", created, events)
		}
		q := record.ProjectRecord(record.RelationOf(table.Collection), record.Columns[stock]("name", "id"))
		got, err := q.Sole(ctx, outer)
		if err != nil || got == nil || *got != created {
			t.Fatalf("projection: %+v %v", got, err)
		}
		return created, abort
	})
	if !errors.Is(txErr, abort) || result != (stock{}) || !slices.Equal(events, []string{"rollback"}) {
		t.Fatalf("outer: %+v %v %v", result, txErr, events)
	}
	if _, err := saved.Exec(ctx, "DELETE FROM stock"); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("retained handle: %v", err)
	}
	if n, err := table.Collection.Count(ctx, db); n != 0 || err != nil {
		t.Fatalf("stock count after rollback: %d %v", n, err)
	}
	tx, err := raw.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	borrowed, ok := sqlite.Wrap(tx).(record.Tx)
	if !ok {
		t.Fatal("wrapped transaction lost its transaction interface")
	}
	if err := borrowed.AfterCommit(func() { t.Error("unmanaged commit") }); !errors.Is(err, record.ErrUnmanagedTransaction) {
		t.Errorf("unmanaged: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}

type rowFailure struct {
	record.DB
	rows record.Rows
}

func (db rowFailure) Query(context.Context, string, ...any) (record.Rows, error) { return db.rows, nil }

type brokenCursor struct{ scan, close error }

func (*brokenCursor) Next() bool          { return true }
func (r *brokenCursor) Scan(...any) error { return r.scan }
func (*brokenCursor) Err() error          { return nil }
func (r *brokenCursor) Close() error      { return r.close }
func TestScanCleanup(t *testing.T) {
	rows := &brokenCursor{scan: errors.New("scan"), close: errors.New("close")}
	err := record.ScanRow(t.Context(), rowFailure{rows: rows}, "", nil)
	if !errors.Is(err, rows.scan) || !errors.Is(err, rows.close) {
		t.Fatalf("lost scan or close failure: %v", err)
	}
}

func TestInvalidModelProjection(t *testing.T) {
	q := record.RelationOf(stockTable(arel.SQLite).Collection)
	for _, columns := range [][]arel.Term[*stock]{
		record.Columns[stock]("id"),
		record.Columns[stock]("id", "id"),
		record.Columns[stock]("id", "missing"),
		{nil, nil},
	} {
		if _, _, err := record.ProjectRecord(q, columns).SQL(); err == nil {
			t.Errorf("accepted invalid projection %v", columns)
		}
	}
}
