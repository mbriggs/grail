package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestReadOnlyCatalog(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeConn(t)
	records := pg.Wrap(db)
	p := inventory.Products
	tea, err := p.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)

	// A failed statement aborts its PostgreSQL transaction. Give each
	// write a savepoint and check the outer reader remains usable.
	opts := pgx.TxOptions{AccessMode: pgx.ReadOnly}
	row, err := pg.Transaction(ctx, db, opts, func(tx pgx.Tx) (inventory.Product, error) {
		work := pg.WrapTx(tx)
		item, soleErr := p.Preload(p.Subscribers).Sole(ctx, work)
		if soleErr != nil || item.Subscribers == nil || item.ID != tea.ID {
			t.Fatal(item, soleErr)
		}
		item.Name = "Coffee"
		for name, write := range map[string]func(record.Tx) error{
			"save": func(child record.Tx) error {
				_, saveErr := p.Save(ctx, child, *item)
				return saveErr
			},
			"destroy": func(child record.Tx) error {
				_, destroyErr := p.Destroy(ctx, child, item.ID, item.LockVersion)
				return destroyErr
			},
			"bulk": func(child record.Tx) error {
				_, updateAllErr := record.RelationOf(p.Collection).Where(p.ID.Eq(item.ID)).UpdateAll(ctx, child, p.Name.Set(item.Name))
				return updateAllErr
			},
		} {
			transactionFuncErr := work.Transaction(ctx, write)
			var violation *pgconn.PgError
			if !errors.As(transactionFuncErr, &violation) || violation.Code != "25006" {
				t.Fatalf("%s: %v", name, transactionFuncErr)
			}
		}
		w := httptest.NewRecorder()
		web.Routes(work).ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/products", nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), ">Tea</a>") {
			t.Fatal(w.Code, w.Body.String())
		}
		return *item, nil
	})
	check(t, err)
	// The transaction owns the restriction. The returned revision still
	// permits an explicit write on a different handle.
	saved, err := p.Save(ctx, records, row)
	check(t, err)
	if saved.Name != "Coffee" || saved.LockVersion != tea.LockVersion+1 {
		t.Fatal(saved)
	}
}
