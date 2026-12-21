package inventory

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

type diagnostic struct{ code, schema, table, column, rule string }

func TestConstraintBeforeRollback(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	for _, drop := range []bool{false, true} {
		conn, err := db.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = pg.Wrap(conn).Transaction(ctx, func(tx record.Tx) error {
			_, createErr := Products.Create(ctx, tx, Products.Name.Set("Tea"), Products.InventoryCount.Set(-1))
			if drop {
				if closeErr := conn.Conn().Close(ctx); closeErr != nil {
					t.Fatal(closeErr)
				}
			}
			return createErr
		})
		conn.Release()
		failure, failed := errors.AsType[*record.RollbackError](err)
		if failed != drop {
			t.Fatal(err)
		}
		if failed {
			if pg.Constraint(err, pg.CheckViolation, "products_inventory_count_check") || report.Single(err) {
				t.Fatal(err)
			}
			err = failure.OpErr
		}
		_, input := errors.AsType[model.Errors[Product]](err)
		if input || !pg.Constraint(err, pg.CheckViolation, "products_inventory_count_check") {
			t.Fatal(err)
		}
		if !report.Single(err) {
			t.Fatalf("connection lost %t, wrong failure attribution: %v", drop, err)
		}
	}
}

// An AFTER trigger's nested write has server context. A BEFORE trigger can
// change the proposed row and return before PostgreSQL checks the constraint.
// Neither the rule name nor an empty Where establishes who supplied the value.
func TestConstraintRewrite(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	records := pg.Wrap(conn)
	_, err = conn.Exec(ctx, `
 CREATE FUNCTION rewrite_stock() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
   IF NEW.name = 'Rewrite' THEN NEW.inventory_count := -1; END IF;
   RETURN NEW;
 END $$;
 CREATE TRIGGER rewrite_stock BEFORE INSERT ON products
 FOR EACH ROW EXECUTE FUNCTION rewrite_stock();
 CREATE FUNCTION copy_stock() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
   INSERT INTO products(name,inventory_count,created_at,updated_at) VALUES('Copy',-1,now(),now());
   RETURN NEW;
 END $$;
 CREATE TRIGGER copy_stock AFTER INSERT ON products
 FOR EACH ROW WHEN (NEW.name = 'Nested') EXECUTE FUNCTION copy_stock();`)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(name string, count int32) diagnostic {
		t.Helper()
		var err error
		if count < 0 {
			// Bypass input validation to obtain a real direct violation.
			_, err = Products.Create(ctx, records, Products.Name.Set(name), Products.InventoryCount.Set(count))
		} else {
			_, err = (ProductInput{Name: name, InventoryCount: count}).Save(ctx, records, 0)
			if _, invalid := errors.AsType[model.Errors[Product]](err); invalid {
				t.Fatal("valid input blamed for trigger failure", err)
			}
		}
		violation, ok := errors.AsType[*pgconn.PgError](err)
		if !ok || violation.Code != pg.CheckViolation || violation.ConstraintName != "products_inventory_count_check" || (violation.Where != "") != (name == "Nested") {
			t.Fatal(name, err)
		}
		return diagnostic{violation.Code, violation.SchemaName, violation.TableName, violation.ColumnName, violation.ConstraintName}
	}
	direct := insert("Direct", -1)
	rewritten := insert("Rewrite", 1)
	nested := insert("Nested", 1)
	if direct != rewritten || direct != nested {
		t.Fatal(direct, rewritten, nested)
	}
	if n, err := Products.Count(ctx, records); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// Keep the generated caller and its arguments fixed. The database changes
// between attempts. A BEFORE trigger returns before the failing check runs.
func TestSubscriptionAttribution(t *testing.T) {
	db := testdb.Postgres(t, os.DirFS("../db/migrate"))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	records := pg.Open(db)
	product, err := Products.Create(ctx, records, Products.Name.Set("Tea"))
	if err != nil {
		t.Fatal(err)
	}
	const email = "buyer@example.org"
	insert := func(db record.DB, id int64, email string) error {
		_, createErr := Subscribers.Create(ctx, db, Subscribers.ProductID.Set(id), Subscribers.Email.Set(email))
		return createErr
	}
	failure := func(err error, code string) diagnostic {
		t.Helper()
		violation, ok := errors.AsType[*pgconn.PgError](err)
		_, invalid := errors.AsType[model.Errors[Subscriber]](err)
		if !ok || invalid || violation.Code != code || violation.TableName != "subscribers" || violation.Where != "" {
			t.Fatal("expected native subscriber failure without statement context", code, err)
		}
		return diagnostic{violation.Code, violation.SchemaName, violation.TableName, violation.ColumnName, violation.ConstraintName}
	}
	// A genuine foreign key failure, and a genuine uniqueness race.
	missing := product.ID + 1
	foreign := failure(insert(records, missing, "parent@example.org"), pg.ForeignKeyViolation)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.Rollback(t, tx)
	if insertErr := insert(pg.WrapTx(tx), product.ID, email); insertErr != nil {
		t.Fatal(insertErr)
	}
	other, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pid := other.Conn().PgConn().PID()
	done := make(chan error, 1)
	go func() { defer other.Release(); done <- insert(pg.Wrap(other), product.ID, email) }()
	testdb.WaitForBlock(t, ctx, tx, pid, done)
	if commitErr := tx.Commit(ctx); commitErr != nil {
		t.Fatal(commitErr)
	}
	duplicate := failure(<-done, pg.UniqueViolation)
	// Both proposed rows are now valid. Only the server changes them.
	second, err := Products.Create(ctx, records, Products.Name.Set("Coffee"))
	if err != nil || second.ID != missing {
		t.Fatal(second.ID, err)
	}
	_, err = db.Exec(ctx, `
 UPDATE subscribers SET email='taken@example.org';
 CREATE FUNCTION rewrite_subscription() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
  IF NEW.email='parent@example.org' THEN NEW.product_id:=0;
  ELSE NEW.email:='taken@example.org'; END IF;
  RETURN NEW;
 END $$;
 CREATE TRIGGER rewrite_subscription BEFORE INSERT ON subscribers
 FOR EACH ROW EXECUTE FUNCTION rewrite_subscription()`)
	if err != nil {
		t.Fatal(err)
	}
	if got := failure(insert(records, missing, "parent@example.org"), pg.ForeignKeyViolation); got != foreign {
		t.Fatal(got, foreign)
	}
	if got := failure(insert(records, product.ID, email), pg.UniqueViolation); got != duplicate {
		t.Fatal(got, duplicate)
	}
	_, err = db.Exec(ctx, `DROP TRIGGER rewrite_subscription ON subscribers;
 CREATE UNIQUE INDEX normalized_email ON subscribers(lower(email))`)
	if err != nil {
		t.Fatal(err)
	}
	if got := failure(insert(records, second.ID, "TAKEN@example.org"), pg.UniqueViolation); got.rule != "normalized_email" {
		t.Fatal(got)
	}
	if n, err := Subscribers.Count(ctx, records); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

// A migration can reuse the same rule name for a different set of fields.
// The previous binary sees the same check diagnostic on the same Save.
func TestReusedStockRule(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Open(db)
	reject := func(sql string) diagnostic {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
		row, err := (ProductInput{Name: "Tea", InventoryCount: 1}).Save(ctx, records, 0)
		violation, ok := errors.AsType[*pgconn.PgError](err)
		_, input := errors.AsType[model.Errors[Product]](err)
		if row.ID != 0 || !ok || input || violation.Code != pg.CheckViolation || violation.Where != "" {
			t.Fatal(err)
		}
		return diagnostic{violation.Code, violation.SchemaName, violation.TableName, violation.ColumnName, violation.ConstraintName}
	}
	const replace = `ALTER TABLE products DROP CONSTRAINT products_inventory_count_check,
 ADD CONSTRAINT products_inventory_count_check CHECK `
	single := reject(replace + "(inventory_count > 1)")
	pair := reject(replace + "(name <> 'Tea' OR inventory_count > 1) NOT VALID")
	if single != pair {
		t.Fatal(single, pair)
	}
	_, err := Products.Create(ctx, records, Products.InventoryCount.Set(2))
	direct, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || direct.Code != "23502" || direct.ColumnName != "name" || direct.Where != "" {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `CREATE FUNCTION erase_name() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN NEW.name:=NULL; RETURN NEW; END $$;
 CREATE TRIGGER erase_name BEFORE INSERT ON products FOR EACH ROW EXECUTE FUNCTION erase_name()`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = (ProductInput{Name: "Tea", InventoryCount: 2}).Save(ctx, records, 0)
	rewritten, ok := errors.AsType[*pgconn.PgError](err)
	_, invalid := errors.AsType[model.Errors[Product]](err)
	if invalid || !ok || rewritten.Code != direct.Code || rewritten.ColumnName != direct.ColumnName || rewritten.ConstraintName != direct.ConstraintName || rewritten.TableName != direct.TableName || rewritten.SchemaName != direct.SchemaName || rewritten.Where != "" {
		t.Fatal(err)
	}
}
