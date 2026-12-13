package inventory

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"grail/internal/testdb"
	"grail/model"
	"grail/record"
	"grail/schema"
)

// Stand in for generated metadata. Only one table and the fields of this
// operation are eligible. Keep the native cause available for diagnostics.
type rejectedProduct struct {
	issues model.Errors[Product]
	cause  error
}

func (e *rejectedProduct) Error() string   { return e.issues.Error() }
func (e *rejectedProduct) Unwrap() []error { return []error{e.issues, e.cause} }

func productFailure(table schema.Table, err error) error {
	// A joined cleanup error must not become a validation response.
	var joined interface{ Unwrap() []error }
	var pg *pgconn.PgError
	if errors.As(err, &joined) || !errors.As(err, &pg) || pg.SchemaName != table.Schema || pg.TableName != table.Name {
		return err
	}
	var columns []string
	code, msg := "invalid", "Is invalid."
	switch pg.Code {
	case record.CheckViolation:
		i := slices.IndexFunc(table.Checks, func(c schema.Check) bool { return c.Name == pg.ConstraintName })
		if i < 0 {
			return err
		}
		columns = table.Checks[i].Columns
	case "23502":
		if !slices.ContainsFunc(table.Columns, func(c schema.Column) bool { return !c.Nullable && c.Name == pg.ColumnName }) {
			return err
		}
		columns = []string{pg.ColumnName}
		code, msg = "required", "Is required."
	default:
		return err
	}
	// A managed column failure can be a programming or deployment error.
	fields := (Product{}).formFields()
	if len(columns) == 0 {
		return err
	}
	failure := &rejectedProduct{cause: err}
	for _, name := range columns {
		i := slices.IndexFunc(fields, func(f model.Attribute[Product]) bool { return f.FieldName(nil) == name })
		if i < 0 {
			return err
		}
		if len(columns) == 1 {
			failure.issues.AddCode(fields[i], code, msg)
			return failure
		}
	}
	failure.issues.AddBase(code, "Product is invalid.")
	return failure
}

func TestProductConstraintInheritance(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	_, err := db.Exec(ctx, `
 ALTER TABLE products ADD CONSTRAINT paired CHECK (name <> 'Pair' OR inventory_count > 0) NOT VALID;
 ALTER TABLE products RENAME CONSTRAINT products_inventory_count_check TO "stock rule";
 CREATE SCHEMA other;
 CREATE TABLE other.products(inventory_count integer CONSTRAINT "stock rule" CHECK (inventory_count >= 0));`)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tables, err := schema.Inspect(ctx, conn.Conn(), "public")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(tables, func(t schema.Table) bool { return t.Name == "products" })
	if i < 0 {
		t.Fatal("missing products")
	}
	table := tables[i]
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for _, tc := range []struct{ name, count, field, code string }{
		{"   ", "0", "name", "invalid"},
		{"Tea", "-1", "inventory_count", "invalid"},
		{"Pair", "0", "", "invalid"},
		{"", "0", "name", "required"},
	} {
		input := url.Values{"product[inventory_count]": {tc.count}}
		if tc.name != "" {
			input.Set("product[name]", tc.name)
		}
		cs := bind(Product{}, input)
		if err := cs.issues.Err(); err != nil {
			t.Fatal(err)
		}
		_, err := record.Transaction(ctx, tx, func(sp pgx.Tx) (Product, error) { return insertCast(ctx, sp, cs) })
		if err == nil {
			t.Fatal("accepted", tc)
		}
		joined := errors.Join(err, errors.New("savepoint cleanup failed"))
		if productFailure(table, joined) != joined {
			t.Fatal("masked cleanup failure")
		}
		failure := productFailure(table, fmt.Errorf("create: %w", err))
		var issues model.Errors[Product]
		var pg *pgconn.PgError
		if !errors.As(failure, &issues) || issues.Len() != 1 || !errors.As(failure, &pg) || !errors.Is(failure, err) {
			t.Fatal(tc, failure)
		}
		for issue := range issues.All() {
			if issue.Field != tc.field || issue.Code != tc.code || failure.Error() != issue.String() {
				t.Fatal(tc, issue)
			}
		}
	}
	// Retry after the failed savepoints. An omitted count uses the SQL default.
	item, err := insertCast(ctx, tx, bind(Product{}, url.Values{"product[name]": {"Tea"}}))
	if err != nil || item.InventoryCount != 0 {
		t.Fatal(item, err)
	}
	if n, err := Products.Count(ctx, tx); err != nil || n != 1 {
		t.Fatal(n, err)
	}

	for _, tc := range []struct{ stmt, code string }{
		{"INSERT INTO other.products VALUES(-1)", "23514"},
		{"UPDATE products SET lock_version=-1", "23514"},
		{"ALTER TABLE products ADD CONSTRAINT newer CHECK(false) NOT VALID; UPDATE products SET name='Tea'", "23514"},
		{"SELECT 1/0", "22012"},
	} {
		err := record.TransactionFunc(ctx, tx, func(sp pgx.Tx) error { _, err := sp.Exec(ctx, tc.stmt); return err })
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != tc.code || productFailure(table, err) != err {
			t.Fatal("unexpected translation", tc, err)
		}
	}
}
