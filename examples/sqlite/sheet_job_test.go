package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record"
)

type sheetLookup struct {
	*countedDB
	failure error
}

func (s *sheetLookup) Query(ctx context.Context, query string, args ...any) (record.Rows, error) {
	if s.failure != nil {
		return nil, s.failure
	}
	return s.countedDB.Query(ctx, query, args...)
}

func TestSheetPrinter(t *testing.T) {
	if got := sheetTrace(t); got != "unavailable\nbefore 5,4,5\nprint true\nbefore 5,6,5\nprint true\nmissing\n" {
		t.Fatal(got)
	}
}

func TestRailsSheetPrinter(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "../../job/testdata/reference_attempts.rb")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if got := sheetTrace(t); got != string(out) {
		t.Fatalf("Rails %s SQLite %s", out, got)
	}
}

func sheetTrace(t *testing.T) string {
	t.Helper()
	ctx, shop := catalog(t)
	db := shop.DB
	offline, busy := errors.New("lookup offline"), errors.New("printer busy")
	lookup := &sheetLookup{shop, offline}
	var trace strings.Builder
	runner := SheetPrinter(lookup)
	runner.AroundPerform = func(ctx context.Context, tx record.Tx, order *SheetOrder, next job.Next) error {
		if tx != nil {
			t.Fatal("external hook got a transaction")
		}
		rows := *order
		fmt.Fprintf(&trace, "before %d,%d,%d\n", rows[0].Record.InventoryCount, rows[1].Record.InventoryCount, rows[2].Record.InventoryCount)
		return next(ctx)
	}
	runner.Rules[0].Handle = func(_ context.Context, _ record.Tx, order *SheetOrder, stop job.Stop) error {
		if !errors.Is(stop.Cause, job.ErrDeserialization) || !stop.Discarded {
			t.Fatal(stop)
		}
		for _, ref := range *order {
			if ref.Record != nil {
				t.Fatal("partial load")
			}
		}
		fmt.Fprintln(&trace, "missing")
		return nil
	}
	var calls int
	poll, registerErr := runner.Handle(func(_ context.Context, _ int64, order SheetOrder) error {
		fmt.Fprintln(&trace, "print", order[0].Record == order[2].Record)
		calls++
		if calls == 1 {
			return busy
		}
		return nil
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	a, b := job.Ref[inventory.Product](int64(1)), job.Ref[inventory.Product](int64(2))
	order := SheetOrder{b, a, b}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(Sheets.Submit(ctx, db, order))
	for i, want := range []error{offline, busy, nil, nil} {
		if i == 2 {
			_, err := (Stock{}).Adjust(ctx, db, 1, 2)
			must(err)
		}
		if i == 3 {
			must(Sheets.Submit(ctx, db, order))
			_, err := db.Exec(ctx, "DELETE FROM placements WHERE product_id=1; DELETE FROM products WHERE id=1")
			must(err)
		}
		jobtest.MakeDue(t, db, Sheets)
		ok, err := poll(ctx)
		if !ok || !errors.Is(err, want) {
			t.Fatal(i, ok, err)
		}
		if i == 0 {
			if !errors.Is(err, job.ErrDeserialization) || errors.Is(err, job.ErrRecordNotFound) {
				t.Fatal(err)
			}
			fmt.Fprintln(&trace, "unavailable")
			lookup.failure = nil
		}
	}
	if !slices.Equal(shop.binds, []int{2, 2, 2}) {
		t.Fatal(shop.binds)
	}
	jobtest.Idle(t, poll)
	return trace.String()
}

// Several quick changes print one sheet with the last count, and a change during the print another.
func TestReprintSheet(t *testing.T) {
	ctx, shop := catalog(t)
	db := shop.DB
	order := SheetOrder{job.Ref[inventory.Product](int64(1))}
	change := func(by int64) {
		t.Helper()
		if err := db.Transaction(ctx, func(tx record.Tx) error {
			if _, err := (Stock{}).Adjust(ctx, tx, 1, by); err != nil {
				return err
			}
			return ReprintSheet(ctx, tx, "tea", order)
		}); err != nil {
			t.Fatal(err)
		}
	}
	var printed []int64
	poll, err := SheetPrinter(db).Handle(func(_ context.Context, _ int64, order SheetOrder) error {
		printed = append(printed, order[0].Record.InventoryCount)
		if len(printed) == 1 {
			change(10)
			change(100)
		}
		return nil
	}).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	before, err := inventory.Products.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	change(1)
	change(1)
	for range 2 {
		if worked, err := poll(ctx); !worked || err != nil {
			t.Fatal(worked, err)
		}
	}
	jobtest.Idle(t, poll)
	if n := before.InventoryCount; !slices.Equal(printed, []int64{n + 2, n + 112}) {
		t.Fatal(n, printed)
	}
}

func TestResolveReference(t *testing.T) {
	ctx, shop := catalog(t)
	db := shop.DB
	type ref = job.Reference[inventory.Product, int64]
	const q job.Queue[ref] = "verify"
	_, err := db.Exec(ctx, "CREATE TABLE audit(id INTEGER)")
	if err != nil {
		t.Fatal(err)
	}
	temp := errors.New("lookup unavailable")
	var calls []string
	r := job.Runner[ref]{Queue: q, Resume: &job.ResumePolicy[ref]{}, Resolve: func(ctx context.Context, tx record.Tx, v *ref) error {
		if !errtree.Exact(job.Pause(ctx), job.ErrInvalidStep) {
			t.Fatal("resolver owns continuation")
		}
		calls = append(calls, "resolve")
		if _, err := tx.Exec(ctx, "INSERT INTO audit VALUES(1)"); err != nil {
			return err
		}
		if len(calls) == 1 {
			return temp
		}
		return v.Resolve(func(id int64) (inventory.Product, error) { return inventory.Products.Find(ctx, tx, id) })
	}, AroundPerform: func(ctx context.Context, tx record.Tx, v *ref, next job.Next) error {
		calls = append(calls, fmt.Sprint("before ", v.Record.InventoryCount))
		return next(ctx)
	}, Rules: []job.Rule[ref]{{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) },
		Handle: func(_ context.Context, _ record.Tx, v *ref, s job.Stop) error {
			key, ok := v.Key()
			if !ok || key != 404 || v.Record != nil || !errors.Is(s.Cause, sql.ErrNoRows) || !errors.Is(s.Cause, job.ErrDeserialization) {
				t.Fatal(key, s)
			}
			calls = append(calls, "missing")
			return nil
		}}}}
	poll, registerErr := r.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, v ref) error {
		calls = append(calls, fmt.Sprint("print ", v.Record.InventoryCount))
		return nil
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	value := job.Ref[inventory.Product](int64(1))
	value.Record = &inventory.Product{InventoryCount: 999}
	if err := q.Submit(ctx, db, value); err != nil {
		t.Fatal(err)
	}
	if ok, err := poll(ctx); !ok || !errors.Is(err, temp) || !errors.Is(err, job.ErrDeserialization) {
		t.Fatal(ok, err)
	}
	if _, err := (Stock{}).Adjust(ctx, db, 1, 10); err != nil {
		t.Fatal(err)
	}
	jobtest.MakeDue(t, db, q)
	if err := q.Submit(ctx, db, job.Ref[inventory.Product](int64(404))); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, true, false} {
		if ok, err := poll(ctx); ok != want || err != nil {
			t.Fatal(ok, err)
		}
	}
	var n int
	if err := record.ScanRow(ctx, db, "SELECT count(*) FROM audit", nil, &n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if !slices.Equal(calls, []string{"resolve", "resolve", "before 14", "print 14", "resolve", "missing"}) {
		t.Fatal(calls)
	}
}
