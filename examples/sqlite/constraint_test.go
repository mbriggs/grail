package sqlite

import (
	"errors"
	"testing"

	inv "grail/examples/sqlite/inventory"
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
		_, err := inv.CreateProduct(ctx, db, p.Name.Set(name), p.InventoryCount.Set(count))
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
	reject("Stock", -1)
	if n, err := p.Count(ctx, db); err != nil || n != before {
		t.Fatal(n, err)
	}
	if _, err := inv.CreateProduct(ctx, db, p.Name.Set("Stock"), p.InventoryCount.Set(0)); err != nil {
		t.Fatal(err)
	}
}
