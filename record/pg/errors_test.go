package pg_test

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	_ "modernc.org/sqlite"
)

func TestUniqueConflict(t *testing.T) {
	const setup = `CREATE TABLE stock_items (sku text, name text, location text);
        CREATE UNIQUE INDEX index_stock_items_on_sku ON stock_items (sku);
        CREATE UNIQUE INDEX names ON stock_items (name,location);
        INSERT INTO stock_items VALUES ('X','tea','store');`
	const one = "INSERT INTO stock_items VALUES ('X','milk','store')"
	const many = "INSERT INTO stock_items VALUES ('Y','tea','store')"
	check := func(t *testing.T, conflict func(error, string, interface{ Name() string }) bool, duplicate, composite error) {
		t.Helper()
		type item struct{}
		const sku = model.Field[item, string]("sku")
		const name = model.Field[item, string]("name")
		const location = model.Field[item, string]("location")
		if duplicate == nil || composite == nil || !conflict(fmt.Errorf("write: %w", duplicate), "stock_items", sku) {
			t.Fatalf("expected specific violation: %v; %v", duplicate, composite)
		}
		if conflict(duplicate, "other", sku) || conflict(duplicate, "stock_items", name) || conflict(composite, "stock_items", name) || conflict(composite, "stock_items", location) {
			t.Fatal("matched different constraint")
		}
		failed := errors.New("cleanup")
		for _, err := range []error{nil, failed, errors.Join(duplicate, failed), &record.RollbackError{OpErr: failed, RollbackErr: duplicate}, &record.RollbackError{OpErr: duplicate, RollbackErr: failed}} {
			if conflict(err, "stock_items", sku) {
				t.Fatalf("masked failure: %v", err)
			}
		}
	}
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), setup); err != nil {
			t.Fatal(err)
		}
		_, duplicate := db.Exec(t.Context(), one)
		_, composite := db.Exec(t.Context(), many)
		check(t, record.IsUniqueConflict, duplicate, composite)
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		if _, err := db.ExecContext(t.Context(), setup); err != nil {
			t.Fatal(err)
		}
		_, duplicate := db.ExecContext(t.Context(), one)
		_, composite := db.ExecContext(t.Context(), many)
		check(t, record.IsUniqueConflict, duplicate, composite)
	})
}

func TestPoolIdentity(t *testing.T) {
	var p *pgxpool.Pool
	if pgdb.Open(p) != nil || pgdb.Wrap(nil) != nil {
		t.Fatal("nil pool wrapped")
	}
	if !pgdb.Open(&pgxpool.Pool{}).(interface{ IsPool() bool }).IsPool() {
		t.Fatal("pool not recognized")
	}
}
