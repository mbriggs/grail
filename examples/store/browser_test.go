package main

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestBrowserStockroom(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	server := httptest.NewServer(web.Routes(pg.Open(db)))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Node(ctx, "testdata/products.mjs", server.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Stockroom: %v\n%s", err, out)
	}

	// One accepted restock, despite a rejected create and competing edits.
	var total, saved, jobs int
	check(t, db.QueryRow(t.Context(), `
		SELECT count(*), count(*) FILTER (WHERE name='Espresso' AND inventory_count=5 AND lock_version=3),
		       (SELECT count(*) FROM grail_jobs.pending WHERE payload->>'ProductID'='1')
		FROM products`).Scan(&total, &saved, &jobs))
	if total != 1 || saved != 1 || jobs != 1 {
		t.Fatalf("products %d, matching revision %d, pending restocks %d", total, saved, jobs)
	}
}
