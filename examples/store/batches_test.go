package main

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestBatchedRestock(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	records := pg.Wrap(db)
	var sizes []int
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) {
		if e.Kind == job.EnqueueAll {
			sizes = append(sizes, e.Count)
		}
	})
	env := job.Environment{Locale: "fr-CA", TimeZone: "America/Toronto"}
	ctx, err := job.WithEnvironment(ctx, env)
	check(t, err)
	input := inventory.ProductInput{Name: "Tea"}
	product, err := input.Save(ctx, records, 0)
	check(t, err)
	_, err = db.Exec(ctx, `INSERT INTO subscribers(product_id,email,created_at)
 SELECT $1,n::text||'@example.org',now() FROM generate_series(1,1003)n`, product.ID)
	check(t, err)
	input.InventoryCount = 1
	// Fail only on the third page. Neither the stock update nor earlier COPYs
	// may survive, even though two successful enqueue events have been observed.
	_, err = db.Exec(ctx, `ALTER TABLE grail_jobs.pending ADD CONSTRAINT stop_late CHECK ((payload->>'SubscriberID')::bigint < 1002)`)
	check(t, err)
	if _, saveErr := input.Save(ctx, records, product.ID); saveErr == nil {
		t.Fatal("expected third page rejection")
	}
	if !slices.Equal(sizes, []int{500, 500, 3}) {
		t.Fatal(sizes)
	}
	var pending, batches int
	check(t, db.QueryRow(ctx, "SELECT (SELECT count(*) FROM grail_jobs.pending), (SELECT count(*) FROM grail_jobs.batches)").Scan(&pending, &batches))
	product, err = inventory.Products.Find(ctx, records, product.ID)
	check(t, err)
	if pending != 0 || batches != 0 || product.InventoryCount != 0 {
		t.Fatal(pending, batches, product)
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT stop_late")
	check(t, err)
	sizes = nil
	_, err = input.Save(ctx, records, product.ID)
	check(t, err)
	var ids int
	check(t, db.QueryRow(ctx, `SELECT count(*),count(distinct batch_id),count(distinct payload->>'SubscriberID') FROM grail_jobs.pending WHERE environment=$1`, env).Scan(&pending, &batches, &ids))
	if pending != 1003 || ids != 1003 || batches != 1 || !slices.Equal(sizes, []int{500, 500, 3}) {
		t.Fatal(pending, batches, ids, sizes)
	}
	// A queue operator cancels this restock before any subscriber is mailed.
	var progress []job.Event
	observed := job.WithObserver(ctx, func(_ context.Context, e job.Event) { progress = append(progress, e) })
	n, err := job.Queue[any]("stockroom.restock").ClearReadyInBatches(observed, pg.Wrap(db), 500)
	check(t, err)
	if n != 1003 || len(progress) != 4 {
		t.Fatal(n, progress)
	}
	for i, want := range []int64{500, 1000, 1003} {
		e := progress[i]
		if e.BatchID == 0 || e.BatchID != progress[0].BatchID || e.CompletedJobs != want || e.PendingJobs != 1003-want || e.Affected != min(500, 1003-int64(i)*500) {
			t.Fatal(i, e)
		}
	}
	if progress[0].Kind != job.BatchProgress || progress[1].Kind != job.BatchProgress || progress[2].Kind != job.FinishBatch || progress[3].Kind != job.ClearReady || progress[3].Affected != 1003 {
		t.Fatal(progress)
	}
}

func TestPostgresCursor(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO products(name,inventory_count,created_at,updated_at)
 SELECT 'tea',0,now(),now() FROM generate_series(1,3);
 INSERT INTO subscribers(product_id,email,created_at)
 SELECT id,n||'@example.org',now() FROM products CROSS JOIN generate_series(1,3)n`)
	check(t, err)
	s := inventory.Subscribers
	opts := record.BatchOptions[inventory.Subscriber]{
		Size: 2, Order: []arel.Order[*inventory.Subscriber]{s.ProductID.Asc(), s.Email.Desc()},
		Start:  &inventory.Subscriber{ProductID: 1, Email: "2@example.org"},
		Finish: &inventory.Subscriber{ProductID: 3, Email: "2@example.org"},
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	var got []int64
	q := record.RelationOf(s.Collection).As("subscriptions").Where(s.ProductID.Gt(0)).ForUpdate().Preload(s.Product)
	check(t, q.FindEach(ctx, pg.Wrap(tx), opts, func(row *inventory.Subscriber) error {
		if row.Product == nil || row.Product.ID != row.ProductID {
			t.Fatal("missing preload")
		}
		got = append(got, row.ProductID*10+int64(row.Email[0]-'0'))
		row.ProductID = 0
		row.Email = "changed"
		if len(got) > 9 {
			t.Fatal("cursor did not advance")
		}
		return nil
	}))
	if !slices.Equal(got, []int64{12, 11, 23, 22, 21, 33, 32}) {
		t.Fatal(got)
	}
	n, err := q.Count(ctx, pg.Wrap(tx))
	check(t, err)
	if n != 9 {
		t.Fatal("scope mutated", n)
	}
}

func TestBatchMembership(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	_, err := db.Exec(ctx, `INSERT INTO products(id,name,created_at,updated_at) OVERRIDING SYSTEM VALUE
 SELECT n,'tea',now(),now() FROM generate_series(10,40,10)n`)
	check(t, err)
	p := inventory.Products
	for _, ranges := range []bool{false, true} {
		tx, beginErr := db.Begin(ctx)
		check(t, beginErr)
		opts := record.BatchOptions[inventory.Product]{Size: 2, UseRanges: ranges}
		var counts []int64
		batchesErr := p.Where(p.Name.Eq("tea")).Limit(4).InBatches(ctx, pg.Wrap(tx), opts, func(page record.Collection[inventory.Product]) error {
			if len(counts) == 0 {
				_, execErr := tx.Exec(ctx, `INSERT INTO products(id,name,created_at,updated_at) OVERRIDING SYSTEM VALUE
    VALUES(15,'tea',now(),now()),(16,'coffee',now(),now())`)
				check(t, execErr)
			}
			n, updateAllErr := page.UpdateAll(ctx, pg.Wrap(tx), p.InventoryCount.Set(7))
			counts = append(counts, n)
			return updateAllErr
		})
		check(t, batchesErr)
		want := []int64{2, 2}
		if ranges {
			want[0]++
		}
		if !slices.Equal(counts, want) {
			t.Fatal(ranges, counts)
		}
		check(t, tx.Rollback(ctx))
	}
	holder, err := pgx.ConnectConfig(ctx, db.Config())
	check(t, err)
	defer testcases.CloseContext(t, holder)
	lock, err := holder.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, lock)
	_, err = lock.Exec(ctx, "SELECT id FROM products WHERE id=20 FOR UPDATE")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "SET LOCAL lock_timeout='1s'")
	check(t, err)
	q := p.ForUpdate().SkipLocked()
	var counts []int64
	erase := func(page record.Collection[inventory.Product]) error {
		n, deleteAllErr := page.DeleteAll(ctx, pg.Wrap(tx))
		counts = append(counts, n)
		return deleteAllErr
	}
	if q.InBatches(ctx, pg.Wrap(tx), record.BatchOptions[inventory.Product]{UseRanges: true}, erase) == nil || len(counts) != 0 {
		t.Fatal("range over locked rows")
	}
	check(t, q.InBatches(ctx, pg.Wrap(tx), record.BatchOptions[inventory.Product]{Size: 2}, erase))
	left, err := p.All(ctx, pg.Wrap(tx))
	check(t, err)
	if !slices.Equal(counts, []int64{2, 1}) || len(left) != 1 || left[0].ID != 20 {
		t.Fatal(counts, left)
	}
}

func TestBatchTupleDelete(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	_, err := db.Exec(ctx, `INSERT INTO products(name,inventory_count,created_at,updated_at)
 SELECT 'tea',0,now(),now() FROM generate_series(1,3);
 INSERT INTO subscribers(product_id,email,created_at)
 SELECT id,n||'@example.org',now() FROM products CROSS JOIN generate_series(1,3)n`)
	check(t, err)
	s := inventory.Subscribers
	for _, ranges := range []bool{false, true} {
		tx, err := db.Begin(ctx)
		check(t, err)
		opts := record.BatchOptions[inventory.Subscriber]{Size: 3, UseRanges: ranges, Order: []arel.Order[*inventory.Subscriber]{s.ProductID.Asc(), s.Email.Desc()}, Finish: &inventory.Subscriber{ProductID: 3, Email: "2@example.org"}}
		var counts []int64
		check(t, s.Offset(1).Limit(5).InBatches(ctx, pg.Wrap(tx), opts, func(page record.Collection[inventory.Subscriber]) error {
			n, deleteAllErr := page.DeleteAll(ctx, pg.Wrap(tx))
			counts = append(counts, n)
			return deleteAllErr
		}))
		left, err := s.Order(s.ProductID.Asc(), s.Email.Desc()).All(ctx, pg.Wrap(tx))
		check(t, err)
		if !slices.Equal(counts, []int64{3, 2}) || len(left) != 4 || left[0].ProductID != 1 || left[0].Email != "3@example.org" || left[1].ProductID != 3 {
			t.Fatal(ranges, counts, left)
		}
		check(t, tx.Rollback(ctx))
	}
}

func TestRestockCommitBoundary(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	records := pg.Wrap(db)
	ctx := t.Context()
	input := inventory.ProductInput{Name: "Tea"}
	p, err := input.Save(ctx, records, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, p.ID, "buyer@example.org"))
	input.InventoryCount = 1
	reader, err := pgx.ConnectConfig(ctx, db.Config().Copy())
	check(t, err)
	defer testcases.CloseContext(t, reader)
	_, err = db.Exec(ctx, `CREATE TEMP TABLE parents(id int PRIMARY KEY);
 CREATE TEMP TABLE children(parent_id int REFERENCES parents DEFERRABLE INITIALLY DEFERRED)`)
	check(t, err)
	assertState := func(source pg.DB, stock int32, version int64) {
		t.Helper()
		stored, err := inventory.Products.Find(ctx, pg.Wrap(source), p.ID)
		check(t, err)
		stats, err := job.Queue[any]("stockroom.restock").Stats(ctx, pg.Wrap(source))
		check(t, err)
		var batches int32
		check(t, source.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.batches").Scan(&batches))
		if stored.InventoryCount != stock || stored.LockVersion != version || stats.Ready != int64(stock) || batches != stock {
			t.Fatal(stored, stats, batches)
		}
	}
	for _, outcome := range []string{"reject", "cancel", "deferred constraint", "commit"} {
		attempt, cancel := context.WithCancel(ctx)
		var events []string
		saved, err := pg.Transaction(attempt, db, func(tx pgx.Tx) (inventory.Product, error) {
			row, err := input.Save(attempt, pg.Wrap(tx), p.ID)
			check(t, err)
			check(t, pg.AfterRollback(tx, func() {
				events = append(events, "rollback")
				assertState(reader, 0, p.LockVersion)
			}))
			check(t, pg.AfterCommit(tx, func() {
				events = append(events, "commit")
				assertState(reader, 1, row.LockVersion)
			}))
			// Save released its savepoint. Only this session can see the restock.
			assertState(tx, 1, p.LockVersion+1)
			assertState(reader, 0, p.LockVersion)
			if len(events) != 0 {
				t.Fatal("premature callback")
			}
			switch outcome {
			case "reject":
				return row, record.ErrStale
			case "cancel":
				cancel()
			case "deferred constraint":
				_, err = tx.Exec(ctx, "INSERT INTO children VALUES(1)")
				check(t, err)
			}
			return row, nil
		})
		cancel()
		switch outcome {
		case "commit":
			check(t, err)
			if saved.ID != p.ID || !slices.Equal(events, []string{"commit"}) {
				t.Fatal(saved, events)
			}
			continue
		case "reject":
			if !errors.Is(err, record.ErrStale) {
				t.Fatal(err)
			}
		case "cancel":
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case "deferred constraint":
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
				t.Fatal(err)
			}
		}
		if saved.ID != 0 || !slices.Equal(events, []string{"rollback"}) {
			t.Fatal(outcome, saved, events)
		}
	}
}

func TestBatchParameterBudget(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	_, err := db.Exec(ctx, `INSERT INTO products(name,inventory_count,created_at,updated_at)
 VALUES ('tea',0,now(),now()), ('coffee',0,now(),now());
 INSERT INTO subscribers(product_id,email,created_at)
 SELECT id,n||'@example.org',now() FROM products CROSS JOIN generate_series(1,9)n`)
	check(t, err)
	// Leave space for only three (product_id,email) tuples, even though the
	// key selection itself can fetch all seven rows with a single LIMIT.
	ids := make([]int64, 65535-6)
	ids[0] = 1
	s := inventory.Subscribers
	opts := record.BatchOptions[inventory.Subscriber]{Order: []arel.Order[*inventory.Subscriber]{s.ProductID.Asc(), s.Email.Desc()}}
	var counts []int64
	err = s.Where(s.ProductID.In(ids...)).Offset(1).Limit(7).InBatches(ctx, records, opts, func(page record.Collection[inventory.Subscriber]) error {
		n, deleteAllErr := page.DeleteAll(ctx, records)
		counts = append(counts, n)
		return deleteAllErr
	})
	check(t, err)
	rows, err := s.Order(s.ProductID.Asc(), s.Email.Asc()).All(ctx, records)
	check(t, err)
	if !slices.Equal(counts, []int64{3, 3, 1}) || len(rows) != 11 || rows[0].Email != "1@example.org" || rows[1].Email != "9@example.org" || rows[2].ProductID != 2 {
		t.Fatal("unexpected delete pages or survivors", counts, len(rows))
	}
}

// One key query fits, but a continuation or the second range relation would
// overflow the extended protocol. No visitor should have run at that point.
func TestBatchPreflight(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	_, err := db.Exec(ctx, `INSERT INTO products(name,inventory_count,created_at,updated_at)
 VALUES ('tea',0,now(),now());
 INSERT INTO subscribers(product_id,email,created_at)
 SELECT id,n||'@example.org',now() FROM products CROSS JOIN generate_series(1,3)n`)
	check(t, err)
	s := inventory.Subscribers
	ids := make([]int64, 65535-2)
	ids[0] = 1
	q := s.Where(s.ProductID.In(ids...))
	opts := record.BatchOptions[inventory.Subscriber]{Size: 1, Order: []arel.Order[*inventory.Subscriber]{s.ProductID.Asc(), s.Email.Desc()}}
	visits := 0
	err = q.FindInBatches(ctx, records, opts, func([]inventory.Subscriber) error { visits++; return nil })
	if err == nil || visits != 0 {
		t.Errorf("loaded batches visited %d pages, err %v", visits, err)
	}
	opts.UseRanges = true
	visits = 0
	err = q.InBatches(ctx, records, opts, func(page record.Collection[inventory.Subscriber]) error { visits++; return nil })
	if err == nil || visits != 0 {
		t.Errorf("range batches visited %d pages, err %v", visits, err)
	}
	// LIMIT rules out any continuation. The single inclusive bound fits exactly.
	check(t, q.Limit(1).InBatches(ctx, records, opts, func(page record.Collection[inventory.Subscriber]) error {
		n, err := page.DeleteAll(ctx, records)
		if n != 1 {
			t.Errorf("deleted %d, want 1", n)
		}
		return err
	}))
}
