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
        CREATE UNIQUE INDEX one_per_sku ON stock_items (sku);
        CREATE UNIQUE INDEX names ON stock_items (name,location);
        INSERT INTO stock_items VALUES ('X','tea','store');`
	const one = "INSERT INTO stock_items VALUES ('X','milk','store')"
	const many = "INSERT INTO stock_items VALUES ('Y','tea','store')"
	check := func(t *testing.T, duplicate, composite error) {
		t.Helper()
		type item struct{}
		table := func(name string) record.Table[item] {
			return record.NewTable(record.Definition[item]{Name: name, Keys: []string{"sku"}, Indexes: []record.UniqueIndex{
				{Name: "one_per_sku", Columns: []string{"sku"}}, {Name: "names", Columns: []string{"name", "location"}},
			}})
		}
		items := table("stock_items")
		const sku = model.Field[item, string]("sku")
		const name = model.Field[item, string]("name")
		const location = model.Field[item, string]("location")
		if duplicate == nil || composite == nil || !items.IsUniqueConflict(fmt.Errorf("write: %w", duplicate), sku) {
			t.Fatalf("expected specific violation: %v; %v", duplicate, composite)
		}
		if table("other").IsUniqueConflict(duplicate, sku) || items.IsUniqueConflict(duplicate, name) || items.IsUniqueConflict(composite, name) || items.IsUniqueConflict(composite, location) {
			t.Fatal("matched different constraint")
		}
		failed := errors.New("cleanup")
		for _, err := range []error{nil, failed, errors.Join(duplicate, failed), &record.RollbackError{OpErr: failed, RollbackErr: duplicate}, &record.RollbackError{OpErr: duplicate, RollbackErr: failed}} {
			if items.IsUniqueConflict(err, sku) {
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
		check(t, duplicate, composite)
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
		check(t, duplicate, composite)
	})
}

func TestPoolIdentity(t *testing.T) {
	var p *pgxpool.Pool
	if pgdb.Wrap(p) != nil || pgdb.Wrap(nil) != nil {
		t.Fatal("nil pool wrapped")
	}
	if !pgdb.Wrap(&pgxpool.Pool{}).(interface{ IsPool() bool }).IsPool() {
		t.Fatal("pool not recognized")
	}
}
