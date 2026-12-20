package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
)

func TestPlacementLinks(t *testing.T) {
	t.Parallel()
	checkPlacementLinks(t, "")
}

func TestRailsPlacementLinks(t *testing.T) {
	checkPlacementLinks(t, testcases.Reference(t, "GRAIL_RAILS_ROOT"))
}

func checkPlacementLinks(t *testing.T, root string) {
	t.Helper()
	ctx, db := catalog(t)
	w, p := inv.Warehouses, inv.Products
	wh, err := w.Find(ctx, db, "CA", "A")
	if err != nil {
		t.Fatal(err)
	}
	product, err := p.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	a, b := bytes.Repeat([]byte("a"), 32), bytes.Repeat([]byte("b"), 32)
	links, err := NewPlacementLinks(a, b)
	if err != nil {
		t.Fatal(err)
	}
	previous, err := NewPlacementLinks(a)
	if err != nil {
		t.Fatal(err)
	}
	if _, newPlacementLinksErr := NewPlacementLinks(nil); !errors.Is(newPlacementLinksErr, signed.ErrKey) {
		t.Fatal(newPlacementLinksErr)
	}
	until := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	// Public edits cannot redirect a link to another loaded identity.
	wh.Region, wh.Code, product.ID = "US", "B", 2
	makeIDs := func(keys PlacementLinks, deadline time.Time) PlacementIDs {
		t.Helper()
		pair, signErr := keys.Sign(wh, product, deadline)
		if signErr != nil {
			t.Fatal(signErr)
		}
		return pair
	}
	fresh, old, expired := makeIDs(links, until), makeIDs(previous, until), makeIDs(links, time.Unix(1, 0))
	draft := p.New()
	draft.ID = 1
	if _, signErr := links.Sign(wh, draft, until); !errors.Is(signErr, signed.ErrInvalid) {
		t.Fatal(signErr)
	}
	if _, signErr := links.Sign(inv.Warehouse{Region: "CA", Code: "A"}, product, until); !errors.Is(signErr, signed.ErrInvalid) {
		t.Fatal(signErr)
	}
	open := func(pair PlacementIDs, warehouses sqlite.Relation[inv.Warehouse], products sqlite.Relation[inv.Product], rotated bool, want error) any {
		t.Helper()
		before := len(db.binds)
		// Keep membership probes on the counted QueryContext path.
		row, got, openErr := links.Open(ctx, struct{ sqlite.DB }{db}, pair, warehouses, products)
		if !errors.Is(openErr, want) || got != rotated {
			t.Fatal(row, got, openErr, want)
		}
		if want != nil {
			if row.ID != 0 || row.Aisle != "" || errtree.Exact(want, signed.ErrInvalid) && len(db.binds) != before {
				t.Fatal(row, db.binds[before:])
			}
			return nil
		}
		if len(db.binds) != before+3 || row.ID != 1 || row.Aisle != "4" || row.ProductID != 1 || row.Region != "ca" || row.WarehouseCode != "A" {
			t.Fatal(row, db.binds[before:])
		}
		return []any{[]string{strings.ToUpper(row.Region), row.WarehouseCode}, row.ProductID, got}
	}
	allowed := func(pair PlacementIDs, rotated bool) any {
		return open(pair, sqlite.RelationOf(w), sqlite.RelationOf(p), rotated, nil)
	}
	trace := []any{
		allowed(fresh, false),
		allowed(old, true),
		open(expired, sqlite.RelationOf(w), sqlite.RelationOf(p), false, signed.ErrInvalid),
		open(fresh, sqlite.RelationOf(w.Where(w.Region.Eq("US"))), sqlite.RelationOf(p), false, sql.ErrNoRows),
		open(fresh, sqlite.RelationOf(w), sqlite.RelationOf(p.Where(p.ID.Eq(2))), false, sql.ErrNoRows),
	}
	allowed(PlacementIDs{old.Warehouse, fresh.Product}, true)
	allowed(PlacementIDs{fresh.Warehouse, old.Product}, true)
	// The native QueryRowContext path also supports a single snapshot.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	row, rotated, err := links.Open(ctx, tx, old, sqlite.RelationOf(w), sqlite.RelationOf(p))
	if rollback := tx.Rollback(); rollback != nil || err != nil || !rotated || row.ID != 1 {
		t.Fatal(row, rotated, err, rollback)
	}
	invalid := func(pair PlacementIDs) {
		t.Helper()
		open(pair, sqlite.RelationOf(w), sqlite.RelationOf(p), false, signed.ErrInvalid)
	}
	invalid(PlacementIDs{fresh.Warehouse, expired.Product})
	invalid(PlacementIDs{fresh.Product, fresh.Warehouse})
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, rotated, openErr := links.Open(canceled, db, old, sqlite.RelationOf(w), sqlite.RelationOf(p)); !errors.Is(openErr, context.Canceled) || rotated {
		t.Fatal(rotated, openErr)
	}
	other, err := signed.New[int64]("product/restock", b)
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := other.SignURL(1, until)
	if err != nil {
		t.Fatal(err)
	}
	invalid(PlacementIDs{fresh.Warehouse, wrong})
	for _, key := range [][]string{{"CA"}, {"CA", "A", "extra"}, {"", "A"}, {"CA", ""}} {
		token, err := links.warehouses.SignURL(key, until)
		if err != nil {
			t.Fatal(err)
		}
		invalid(PlacementIDs{token, fresh.Product})
	}
	var relay struct {
		Trace  json.RawMessage
		Tokens []PlacementIDs
	}
	if root != "" {
		out := runActiveRecord(t, root, testdb.Postgres(t).Config().ConnString(), "signed_ids.rb", []PlacementIDs{fresh, old, expired})
		if err := json.Unmarshal(out, &relay); err != nil || len(relay.Tokens) != 2 || relay.Tokens[0] == relay.Tokens[1] {
			t.Fatal(string(out), err)
		}
		for _, pair := range relay.Tokens {
			allowed(pair, false)
		}
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM products WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	trace = append(trace, open(fresh, sqlite.RelationOf(w), sqlite.RelationOf(p), false, sql.ErrNoRows))
	if root != "" {
		got, err := json.Marshal(trace)
		if err != nil || !bytes.Equal(got, relay.Trace) {
			t.Fatalf("Rails %s Go %s %v", relay.Trace, got, err)
		}
	}
}
