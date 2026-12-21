package sqlite

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	record "github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// A printer can work from a read-only copy while the shop keeps selling.
// Take the first copy from another connection inside a pending stock edit.
func TestStockSnapshotLag(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "shop.db")
	writer, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, writer)
	exporter, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, exporter)
	snapshot := func() *sql.DB {
		t.Helper()
		file := filepath.Join(t.TempDir(), "printer.db")
		if backupErr := sqlite.Backup(ctx, exporter, file); backupErr != nil {
			t.Fatal(backupErr)
		}
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(file), RawQuery: "mode=ro"}
		db, openErr := sql.Open("sqlite", u.String())
		if openErr != nil {
			t.Fatal(openErr)
		}
		t.Cleanup(func() {
			if closeErr := db.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		})
		return db
	}
	original, err := (inventory.ProductInput{Name: "Tea"}).Create(ctx, sqlite.Wrap(writer))
	if err != nil {
		t.Fatal(err)
	}
	read := func(db *sql.DB, count, revision int64) inventory.Product {
		t.Helper()
		row, findErr := inventory.Products.Find(ctx, sqlite.Wrap(db), original.ID)
		if findErr != nil {
			t.Fatal(findErr)
		}
		var jobs, messages int64
		countErr := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM grail_jobs_pending),
 (SELECT count(*) FROM grail_cable_messages)`).Scan(&jobs, &messages)
		if countErr != nil || row.InventoryCount != count || row.LockVersion != revision || jobs != revision || messages != revision {
			t.Fatalf("stock %d revision %d jobs %d messages %d: %v", row.InventoryCount, row.LockVersion, jobs, messages, countErr)
		}
		return row
	}
	var old *sql.DB
	stock := Stock{LabelAt: &time.Time{}}
	abort := errors.New("cancel shipment")
	_, err = sqlite.Transaction(ctx, writer, func(tx *sqlite.Tx) (inventory.Product, error) {
		row, updateErr := stock.Update(ctx, tx, original, 7)
		if updateErr != nil {
			return row, updateErr
		}
		old = snapshot()
		read(old, 0, 0)
		return row, abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	read(writer, 0, 0)
	if _, err := stock.Update(ctx, writer, original, 4); err != nil {
		t.Fatal(err)
	}
	stale := read(old, 0, 0)
	if _, err := stock.Update(ctx, writer, stale, 9); !errors.Is(err, record.ErrStale) {
		t.Fatalf("stale edit: %v", err)
	}
	read(writer, 4, 1)
	read(snapshot(), 4, 1)
	read(old, 0, 0)
}

func TestCatalogSnapshot(t *testing.T) {
	ctx, shop := catalog(t)
	shop.DB.SetMaxOpenConns(2)
	find := func(db sqlite.DB) (inventory.Product, error) {
		return inventory.Products.Find(ctx, sqlite.Wrap(db), 1)
	}
	product, err := sqlite.Snapshot(ctx, shop.DB, func(reader sqlite.DB) (inventory.Product, error) {
		first, err := find(reader)
		if err != nil {
			return first, err
		}
		if _, err := shop.DB.ExecContext(ctx, "UPDATE products SET name='Mint' WHERE id=1"); err != nil {
			return first, err
		}
		return find(reader)
	})
	if err != nil || product.Name != "Green" {
		t.Fatal(product.Name, err)
	}
	current, err := find(shop.DB)
	if err != nil || current.Name != "Mint" {
		t.Fatal(current.Name, err)
	}
}
