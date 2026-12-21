package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Two different failures from one generated INSERT can have identical
// diagnostics. Even the CHECK expression does not establish field ownership.
func TestSQLiteConstraintAttribution(t *testing.T) {
	ctx, db := catalog(t)
	p := inv.Products
	_, err := db.ExecContext(ctx, `
 CREATE TABLE audit(name TEXT NOT NULL CHECK (trim(name) <> ''));
 CREATE TRIGGER record_product AFTER INSERT ON products WHEN NEW.name = 'Valid'
 BEGIN
  INSERT INTO audit(name) VALUES(' ');
 END;`)
	if err != nil {
		t.Fatal(err)
	}
	before, err := p.Count(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	reject := func(name string, count int64) string {
		t.Helper()
		_, createErr := inv.Products.Create(ctx, db, p.Name.Set(name), p.InventoryCount.Set(count))
		var native interface{ Code() int }
		if !errors.As(createErr, &native) || native.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK {
			t.Fatal(name, createErr)
		}
		return createErr.Error()
	}
	direct := reject(" ", 0)
	trigger := reject("Valid", 0)
	if direct != trigger {
		t.Fatalf("driver now distinguishes direct and trigger failures: %q vs %q", direct, trigger)
	}
	// The operation can diagnose blank input before SQL. The identical
	// diagnostic on valid input must stay a database failure.
	_, err = (inv.ProductInput{Name: " "}).Create(ctx, db)
	issues, invalid := errors.AsType[model.Errors[inv.Product]](err)
	var native interface{ Code() int }
	if !invalid || issues.Message(p.Name) == "" || errors.As(err, &native) {
		t.Fatal("expected name validation before SQL", err)
	}
	row, err := (inv.ProductInput{Name: "Valid"}).Create(ctx, db)
	_, invalid = errors.AsType[model.Errors[inv.Product]](err)
	if row.ID != 0 || invalid || !errors.As(err, &native) || native.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK || err.Error() != trigger {
		t.Fatal("expected native trigger failure", row.ID, err)
	}
	reject("Stock", -1)
	if n, err := p.Count(ctx, db); err != nil || n != before {
		t.Fatal(n, err)
	}
	if _, err := inv.Products.Create(ctx, db, p.Name.Set("Stock"), p.InventoryCount.Set(0)); err != nil {
		t.Fatal(err)
	}
}

// Each of two products may reference a missing category. The outer
// transaction can still create either category after both savepoints close.
func TestDeferredCategoryHistories(t *testing.T) {
	runCase := testcases.Expect(t, 4*4)
	for missing := range 4 {
		for repair := range 4 {
			runCase(fmt.Sprintf("missing=%02b/repair=%02b", missing, repair), func(t *testing.T) {
				checkDeferredCategories(t, missing, repair)
			})
		}
	}
}

func checkDeferredCategories(t *testing.T, missing, repair int) {
	t.Helper()
	ctx, db := catalog(t)
	p := inv.Products
	var committed, rolledBack [2]int
	var released int
	row, err := sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (inv.Product, error) {
		if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys=ON"); err != nil {
			return inv.Product{}, err
		}
		var last inv.Product
		for i := range 2 {
			id := int64(1)
			if missing&(1<<i) != 0 {
				id = int64(10 + i)
			}
			product, err := sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (inv.Product, error) {
				if err := sqlite.AfterCommit(sp, func() { committed[i]++ }); err != nil {
					return inv.Product{}, err
				}
				if err := sqlite.AfterRollback(sp, func() { rolledBack[i]++ }); err != nil {
					return inv.Product{}, err
				}
				return inv.Products.Create(ctx, sp, p.Name.Set(fmt.Sprintf("import-%d", i)), p.InventoryCount.Set(0), p.CategoryID.Set(id))
			})
			if err != nil {
				return inv.Product{}, err
			}
			last = product
			released++
		}
		for i := range 2 {
			if repair&(1<<i) != 0 {
				if _, err := tx.ExecContext(ctx, "INSERT INTO categories(id,name) VALUES (?,?)", 10+i, fmt.Sprintf("category-%d", i)); err != nil {
					return inv.Product{}, err
				}
			}
		}
		return last, nil
	})
	if released != 2 {
		t.Fatal("savepoint rejected", released, err)
	}
	n, countErr := p.Where(p.Name.Like("import-%")).Count(ctx, db)
	if countErr != nil {
		t.Fatal(countErr)
	}
	if missing&^repair == 0 {
		if err != nil || row.ID == 0 || n != 2 || committed != [2]int{1, 1} || rolledBack != [2]int{} {
			t.Fatal(err, row.ID, n, committed, rolledBack)
		}
	} else {
		var native interface{ Code() int }
		if !errors.As(err, &native) || native.Code() != sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY || row.ID != 0 || n != 0 || committed != [2]int{} || rolledBack != [2]int{1, 1} {
			t.Fatal(err, row.ID, n, committed, rolledBack)
		}
	}
}

// Replay the same generated call after making its inputs valid. An AFTER
// trigger now causes the violation on a different row of the same table.
func TestSQLiteNestedConstraint(t *testing.T) {
	ctx, db := catalog(t)
	c := inv.Categories
	reject := func(name string, parent int64, code int) string {
		t.Helper()
		row, err := c.Create(ctx, db, c.Name.Set(name), c.ParentID.Set(parent))
		native, ok := errors.AsType[*driver.Error](err)
		_, input := errors.AsType[model.Errors[inv.Category]](err)
		if !ok || native.Code() != code || input || row.ID != 0 {
			t.Fatal(name, err)
		}
		return err.Error()
	}
	unique := reject("Tea", 1, sqlite3.SQLITE_CONSTRAINT_UNIQUE)
	_, absent := c.Create(ctx, db, c.ParentID.Set(1))
	native, ok := errors.AsType[*driver.Error](absent)
	if !ok || native.Code() != sqlite3.SQLITE_CONSTRAINT_NOTNULL {
		t.Fatal(absent)
	}
	fk := reject("Gift", 10, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY)
	_, err := db.ExecContext(ctx, `
 UPDATE categories SET name='Coffee' WHERE name='Tea';
 INSERT INTO categories(id,name) VALUES (10,'Parent');
 CREATE TRIGGER add_related AFTER INSERT ON categories WHEN NEW.name IN ('Tea','Gift','Missing')
 BEGIN
  INSERT INTO categories(name,parent_id)
  VALUES (CASE NEW.name WHEN 'Tea' THEN 'Coffee' WHEN 'Missing' THEN NULL ELSE 'Accessory' END,
          CASE NEW.name WHEN 'Tea' THEN 1 ELSE 99 END);
 END;`)
	if err != nil {
		t.Fatal(err)
	}
	if got := reject("Tea", 1, sqlite3.SQLITE_CONSTRAINT_UNIQUE); got != unique {
		t.Fatal(got, unique)
	}
	if got := reject("Gift", 10, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY); got != fk {
		t.Fatal(got, fk)
	}
	if got := reject("Missing", 1, sqlite3.SQLITE_CONSTRAINT_NOTNULL); got != absent.Error() {
		t.Fatal(got, absent)
	}
	if n, err := c.Count(ctx, db); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}

func TestSQLiteContendedConstraint(t *testing.T) {
	ctx, db := catalog(t)
	db.SetMaxOpenConns(2)
	c := inv.Categories
	results := make(chan error, 2)
	start := make(chan struct{})
	for range 2 {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		go func(conn *sql.Conn) {
			defer testcases.Close(t, conn)
			select {
			case <-start:
			case <-ctx.Done():
				return
			}
			_, err := c.Create(ctx, sqlite.Wrap(conn), c.Name.Set("Coffee"))
			results <- err
		}(conn)
	}
	close(start)
	winner, conflict := <-results, <-results
	if winner != nil {
		winner, conflict = conflict, winner
	}
	native, ok := errors.AsType[*driver.Error](conflict)
	if winner != nil || !ok || native.Code() != sqlite3.SQLITE_CONSTRAINT_UNIQUE || !report.Single(conflict) {
		t.Fatal(winner, conflict)
	}
	// A nested INSERT OR ROLLBACK ends the transaction before the managed
	// rollback. Even a familiar first cause must not hide the second error.
	_, err := db.ExecContext(ctx, `
 CREATE TRIGGER audit_category AFTER INSERT ON categories WHEN NEW.name='Order'
 BEGIN INSERT OR ROLLBACK INTO categories(name) VALUES('Coffee'); END;`)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (inv.Category, error) {
		return c.Create(ctx, tx, c.Name.Set("Order"))
	})
	failure, failed := errors.AsType[*sqlite.RollbackError](err)
	if !failed {
		t.Fatal(err)
	}
	cause, ok := errors.AsType[*driver.Error](failure.OpErr)
	_, input := errors.AsType[model.Errors[inv.Category]](err)
	if !ok || cause.Code() != native.Code() || input || report.Single(err) || row.ID != 0 {
		t.Fatal("lost rollback failure", err)
	}
	if n, err := c.Count(ctx, db); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}
