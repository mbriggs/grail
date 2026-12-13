package sqlite

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	inv "grail/examples/sqlite/inventory"
	"grail/record"
	"grail/record/sqlite"
)

func TestDeferredCatalogTouch(t *testing.T) {
	ctx, db := catalog(t)
	p := inv.Products
	if err := inv.TouchProductLater(ctx, db.DB, 1, 0); !errors.Is(err, record.ErrUnmanagedTransaction) {
		t.Fatal(err)
	}
	stamp := time.Unix(5000, 0).UTC()
	rollback := errors.New("rollback")
	var closed *sqlite.Tx
	_, err := sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (int, error) {
		_, err := sqlite.Savepoint(ctx, tx, func(sp *sqlite.Tx) (int, error) {
			closed = sp
			at := stamp
			cols := record.Timestamps[inv.Product]{p.CreatedAt}
			err := inv.TouchProductLater(ctx, sp, 1, 0, record.TouchOptions[inv.Product]{Time: &at, Columns: cols, PreserveLockVersion: true})
			at = time.Time{}
			cols[0] = nil
			return 0, err
		})
		if err != nil {
			return 0, err
		}
		_, err = sqlite.Savepoint(ctx, tx, func(sp *sqlite.Tx) (int, error) {
			if err := inv.TouchProductLater(ctx, sp, 1, 0); err != nil {
				return 0, err
			}
			if err := inv.TouchProductLater(ctx, sp, 2, 99); err != nil {
				return 0, err
			}
			return 0, rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		got, err := inv.FindProduct(ctx, tx, 1)
		if err != nil || got.UpdatedAt.Equal(stamp) {
			t.Fatal(got, err)
		}
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := inv.TouchProductLater(ctx, closed, 1, 0); !errors.Is(err, sql.ErrTxDone) {
		t.Fatal(err)
	}
	got, err := inv.FindProduct(ctx, db, 1)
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
		if err := inv.TouchProductLater(ctx, tx, 1, 0); err != nil {
			return 0, err
		}
		return 5, inv.TouchProductLater(ctx, tx, 2, 99)
	})
	if !errors.Is(err, record.ErrStale) || rolled != 1 || n != 0 {
		t.Fatal(n, err, rolled)
	}
	got, err = inv.FindProduct(ctx, db, 1)
	if err != nil || !got.UpdatedAt.Equal(stamp) || got.LockVersion != 0 {
		t.Fatal(got, err)
	}
	n64, err := inv.Placements.Where(inv.Placements.Aisle.Eq("changed")).Count(ctx, db)
	if err != nil || n64 != 0 {
		t.Fatal(n64, err)
	}
}

func TestCatalogTimestampBoundary(t *testing.T) {
	ctx, db := catalog(t)
	p := inv.Products
	product, err := inv.FindProduct(ctx, db, 1)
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
	_, err = sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (int, error) {
		return 0, inv.TouchProductLater(ctx, tx, 1, 0, record.TouchOptions[inv.Product]{Time: &at})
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
