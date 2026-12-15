package sqlite

import (
	"errors"
	"fmt"
	"testing"

	inv "grail/examples/sqlite/inventory"
	"grail/internal/testcases"
	"grail/model"
	"grail/record/sqlite"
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
		_, err := inv.Products.Create(ctx, db, p.Name.Set(name), p.InventoryCount.Set(count))
		var native interface{ Code() int }
		if !errors.As(err, &native) || native.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK {
			t.Fatal(name, err)
		}
		return err.Error()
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
			product, err := sqlite.Savepoint(ctx, tx, func(sp *sqlite.Tx) (inv.Product, error) {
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
