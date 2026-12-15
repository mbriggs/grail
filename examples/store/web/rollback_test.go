package web

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/examples/store/inventory"
	"grail/internal/testdb"
	"grail/report"
)

// Cancel just the rollback statement after a real SELECT FOR UPDATE.
type cancelRollback struct{}

func (cancelRollback) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.EqualFold(data.SQL, "rollback") {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}

func (cancelRollback) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestStaleEditRollbackFailure(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	p, err := inventory.Products.Create(ctx, db, inventory.Products.Name.Set("Tea"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := db.Config().ConnConfig
	cfg.Tracer = cancelRollback{}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var events []report.Event
	ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { events = append(events, e) })
	r := httptest.NewRequestWithContext(ctx, "PATCH", "/products/1", nil)
	r.SetPathValue("id", fmt.Sprint(p.ID))
	r.PostForm = url.Values{"product[name]": {"Coffee"}, "product[inventory_count]": {"1"}, "version": {fmt.Sprint(p.LockVersion + 1)}}
	w := httptest.NewRecorder()
	Products{DB: conn, Paths: "/products"}.Update(w, r)
	if w.Code != 500 || len(events) != 1 || events[0].Handled || !errors.Is(events[0].Err, inventory.ErrStale) || !errors.Is(events[0].Err, context.Canceled) {
		t.Fatalf("status %d, reports %+v", w.Code, events)
	}
}
