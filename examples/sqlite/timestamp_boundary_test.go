package sqlite

import (
	"context"
	"database/sql"
	"testing"
	"time"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	record "github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestCatalogTimestampBoundary(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	checkTimestampBoundary(t, ctx, db.DB)
}

// An existing Rails inventory has the same Go shape, but its SQLite
// driver returns strings for t.timestamps with the default precision.
func TestRailsInventoryTimestamps(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `CREATE TABLE products (
	  id INTEGER PRIMARY KEY, name TEXT, inventory_count INTEGER,
	  created_at datetime(6) NOT NULL, updated_at datetime(6) NOT NULL,
	  lock_version INTEGER, category_id INTEGER, gallery TEXT);
	INSERT INTO products VALUES(1,'Tea',4,'2025-01-02 03:04:05.123456','2025-01-02 03:04:05.123456',0,NULL,'')`)
	if err != nil {
		t.Fatal(err)
	}
	checkTimestampBoundary(t, ctx, db)
}

func checkTimestampBoundary(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	p := inv.Products
	product, err := inv.Products.Find(ctx, sqlite.Wrap(db), 1)
	if err != nil {
		t.Fatal(err)
	}
	match := func(at time.Time) {
		t.Helper()
		got, readErr := p.Where(p.ID.Eq(1), p.UpdatedAt.Eq(at)).First(ctx, sqlite.Wrap(db))
		if readErr != nil || !got.UpdatedAt.Equal(at) {
			t.Errorf("lookup %v: got %v, %v", at, got.UpdatedAt, readErr)
		}
	}
	match(product.UpdatedAt)
	at := product.UpdatedAt.Add(123 * time.Millisecond).In(time.FixedZone("east", 9*3600))
	_, err = p.Touch(ctx, sqlite.Wrap(db), 1, product.LockVersion, record.TouchOptions[inv.Product]{Time: &at})
	if err != nil {
		t.Fatal(err)
	}
	match(at)
	var stored string
	if err := db.QueryRowContext(ctx, "SELECT CAST(updated_at AS TEXT) FROM products WHERE id=1").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := at.UTC().Format("2006-01-02 15:04:05.000000"); stored != want {
		t.Errorf("stored %q want %q", stored, want)
	}
}
