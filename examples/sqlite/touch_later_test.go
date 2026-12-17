package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestDeferredCatalogTouch(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	if err := inv.Products.TouchLater(ctx, db.DB, 1, 0); !errors.Is(err, record.ErrUnmanagedTransaction) {
		t.Fatal(err)
	}
	stamp := time.Unix(5000, 0).UTC()
	rollback := errors.New("rollback")
	var closed *sqlite.Tx
	_, err := sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (int, error) {
		_, err := sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (int, error) {
			closed = sp
			at := stamp
			cols := record.Timestamps[inv.Product]{p.CreatedAt}
			err := inv.Products.TouchLater(ctx, sp, 1, 0, record.TouchOptions[inv.Product]{Time: &at, Columns: cols, PreserveLockVersion: true})
			at = time.Time{}
			cols[0] = nil
			return 0, err
		})
		if err != nil {
			return 0, err
		}
		_, err = sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (int, error) {
			if err := inv.Products.TouchLater(ctx, sp, 1, 0); err != nil {
				return 0, err
			}
			if err := inv.Products.TouchLater(ctx, sp, 2, 99); err != nil {
				return 0, err
			}
			return 0, rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		got, err := inv.Products.Find(ctx, tx, 1)
		if err != nil || got.UpdatedAt.Equal(stamp) {
			t.Fatal(got, err)
		}
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := inv.Products.TouchLater(ctx, closed, 1, 0); !errors.Is(err, sql.ErrTxDone) {
		t.Fatal(err)
	}
	got, err := inv.Products.Find(ctx, db, 1)
	if err != nil || !got.CreatedAt.Equal(stamp) || !got.UpdatedAt.Equal(stamp) || got.LockVersion != 0 {
		t.Fatal(got, err)
	}
	var rolled int
	n, err := sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (int, error) {
		if err := sqlite.AfterRollback(tx, func() { rolled++ }); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE placements SET aisle='changed'"); err != nil {
			return 0, err
		}
		if err := inv.Products.TouchLater(ctx, tx, 1, 0); err != nil {
			return 0, err
		}
		return 5, inv.Products.TouchLater(ctx, tx, 2, 99)
	})
	if !errors.Is(err, record.ErrStale) || rolled != 1 || n != 0 {
		t.Fatal(n, err, rolled)
	}
	got, err = inv.Products.Find(ctx, db, 1)
	if err != nil || !got.UpdatedAt.Equal(stamp) || got.LockVersion != 0 {
		t.Fatal(got, err)
	}
	n64, err := inv.Placements.Where(inv.Placements.Aisle.Eq("changed")).Count(ctx, db)
	if err != nil || n64 != 0 {
		t.Fatal(n64, err)
	}
}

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
	defer db.Close()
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
	product, err := inv.Products.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	match := func(at time.Time) {
		t.Helper()
		got, err := p.Where(p.ID.Eq(1), p.UpdatedAt.Eq(at)).First(ctx, db)
		if err != nil || !got.UpdatedAt.Equal(at) {
			t.Errorf("lookup %v: got %v, %v", at, got.UpdatedAt, err)
		}
	}
	match(product.UpdatedAt)
	at := product.UpdatedAt.Add(123 * time.Millisecond).In(time.FixedZone("east", 9*3600))
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		return 0, inv.Products.TouchLater(ctx, tx, 1, 0, record.TouchOptions[inv.Product]{Time: &at})
	})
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

func TestScopedDeferredTouches(t *testing.T) {
	ctx, db := catalog(t)
	p := inv.Products
	at := time.Unix(321, 0).UTC()
	run := func(expected int64) error {
		_, err := sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (int, error) {
			for id := int64(1); id <= 3; id++ {
				opts := record.TouchOptions[inv.Product]{Time: &at, PreserveLockVersion: id == 2}
				version := int64(0)
				if id == 2 {
					version = expected
				}
				if err := inv.Products.TouchLater(ctx, tx, id, version, opts); err != nil {
					return 0, err
				}
			}
			_, err := sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (int, error) {
				rows, err := inv.Products.UpdateCountersWhere(ctx, sp, p.Where(p.ID.In(1, 2)), record.Add(p.InventoryCount, 1))
				if err != nil || len(rows) != 2 {
					t.Fatal(rows, err)
				}
				return 0, nil
			})
			if err != nil {
				return 0, err
			}
			rows, err := inv.Products.TouchWhere(ctx, tx, p.Where(p.ID.In(2, 3)))
			if err != nil || len(rows) != 2 {
				t.Fatal(rows, err)
			}
			return 0, nil
		})
		return err
	}
	if err := run(2); !errors.Is(err, record.ErrStale) {
		t.Fatalf("future version caught up: %v", err)
	}
	if err := run(0); err != nil {
		t.Fatal(err)
	}
	for i, n := range []int64{5, 6, 0} {
		row, err := inv.Products.Find(ctx, db, int64(i+1))
		if err != nil || row.InventoryCount != n || row.LockVersion != 2 || !row.UpdatedAt.Equal(at) {
			t.Fatalf("product %d: %+v %v", i+1, row, err)
		}
	}
}
