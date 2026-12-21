package main

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestSubscriberLookup(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p, s := inv.Products, inv.Subscribers
	product, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)
	match := p.Subscribers.For(&product).Where(s.Email.Eq("a@example.org"))
	lookup := record.Lookup[inv.Subscriber]{Match: match.CreateWith(s.Token.Set("first"), s.Email.Set("ignored"), s.ProductID.Set(-1)), UniqueIndex: "subscribers_product_id_email_key"}
	a, created, err := inv.Subscribers.FindOrCreate(ctx, records, lookup)
	check(t, err)
	if !created || a.ProductID != product.ID || a.Token != "first" || a.Email != "a@example.org" || a.CreatedAt.IsZero() {
		t.Fatal(a, created)
	}
	lookup.Match = match.CreateWith(s.Token.Set("second"))
	for _, find := range []func(context.Context, record.DB, record.Lookup[inv.Subscriber]) (inv.Subscriber, bool, error){inv.Subscribers.FindOrCreate, inv.Subscribers.CreateOrFind} {
		existing, created, findErr := find(ctx, records, lookup)
		check(t, findErr)
		if created || existing.Token != "first" || existing.ID != a.ID {
			t.Fatal(existing, created)
		}
	}
	// A match on a subset of the key attributes is insufficient.
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.RollbackContext(ctx, t, tx)
	lookup.Match = match.Where(s.Token.Eq("wrong"))
	if _, created, createOrFindErr := inv.Subscribers.CreateOrFind(ctx, pg.Wrap(tx), lookup); created || !errors.Is(createOrFindErr, sql.ErrNoRows) {
		t.Fatal(created, createOrFindErr)
	}
	_, err = inv.Subscribers.Find(ctx, pg.Wrap(tx), a.ID)
	check(t, err)
	check(t, tx.Rollback(ctx))
	lookup.Match = p.Subscribers.For(&product).Where(s.Email.Eq("b@example.org")).CreateWith(s.Token.Set(a.Token))
	if _, _, createOrFindErr := inv.Subscribers.CreateOrFind(ctx, records, lookup); !pg.Constraint(createOrFindErr, pg.UniqueViolation, "subscribers_token_key") {
		t.Fatal(createOrFindErr)
	}
	lookup.UniqueIndex = ""
	if _, _, createOrFindErr := inv.Subscribers.CreateOrFind(ctx, records, lookup); !errors.Is(createOrFindErr, sql.ErrNoRows) {
		t.Fatal(createOrFindErr)
	}
	check(t, inv.Subscribe(ctx, records, product.ID, " A@example.org "))
	n, err := s.Count(ctx, records)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
}

func TestConcurrentFindOrCreate(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	records := pg.Wrap(db)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	other, err := pgx.ConnectConfig(ctx, db.Config().Copy())
	check(t, err)
	defer testcases.CloseContext(t, other)
	product, err := inv.Products.Create(ctx, records, inv.Products.Name.Set("Tea"))
	check(t, err)
	lookup := record.Lookup[inv.Subscriber]{Match: inv.Products.Subscribers.For(&product).Where(inv.Subscribers.Email.Eq("race@example.org"))}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.RollbackContext(ctx, t, tx)
	first, created, err := inv.Subscribers.CreateOrFind(ctx, pg.Wrap(tx), lookup)
	check(t, err)
	if !created {
		t.Fatal(first)
	}
	contender, err := other.Begin(ctx)
	check(t, err)
	type result struct {
		row     inv.Subscriber
		err     error
		created bool
	}
	done := make(chan result, 1)
	stopped := make(chan struct{})
	defer func() { cancel(); <-stopped }()
	pid := other.PgConn().PID()
	go func() {
		defer close(stopped)
		r, c, e := inv.Subscribers.FindOrCreate(ctx, pg.Wrap(contender), lookup)
		done <- result{row: r, created: c, err: e}
	}()
	// The contender's SELECT missed the uncommitted row. Wait for its INSERT
	// to reach the database before releasing the unique index conflict.
	testdb.WaitForBlock(t, ctx, tx, pid, done)
	check(t, tx.Commit(ctx))
	got := <-done
	defer testdb.Rollback(t, contender)
	check(t, got.err)
	if got.created || got.row.ID != first.ID || got.row.Token != first.Token {
		t.Fatal(got)
	}
	_, err = inv.Subscribers.Where(inv.Subscribers.ID.Eq(first.ID)).ForUpdate().NoWait().Take(ctx, records)
	var pgerr *pgconn.PgError
	if !errors.As(err, &pgerr) || pgerr.Code != "55P03" {
		t.Fatal("fallback did not hold the row lock", err)
	}
	check(t, contender.Commit(ctx))
}

// The owner has changed since the edit began. At Read Committed the
// waiting UPDATE must recheck the owner against the newly committed row.
func TestSubscriberTransfer(t *testing.T) {
	db := storeDB(t)
	records := pg.Wrap(db)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	other, err := pgx.ConnectConfig(ctx, db.Config().Copy())
	check(t, err)
	defer testcases.CloseContext(t, other)
	pid := other.PgConn().PID()
	p, s := inv.Products, inv.Subscribers
	a, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)
	b, err := inv.Products.Create(ctx, records, p.Name.Set("Coffee"))
	check(t, err)
	c, err := inv.Products.Create(ctx, records, p.Name.Set("Juice"))
	check(t, err)
	type scope = record.Relation[inv.Subscriber]
	group := func(q scope) scope { return q.GroupBy(arel.ColumnOf(s.ID)).Limit(1) }
	joined := func(q scope) scope {
		return q.Join(arel.On(s.ProductID, p, p.ID)).GroupBy(arel.ColumnOf(s.ID))
	}
	// Select the subscriber by ID from the old snapshot. Only the outer
	// predicate can still exclude a transfer while the write waits.
	guarded := func(filter record.Predicate[inv.Subscriber]) func(scope) scope {
		return func(q scope) scope {
			return record.RelationOf(s.Collection).Where(filter.And(s.ID.InQuery(s.ID.SelectFrom(q)))).GroupBy(arel.ColumnOf(s.ID))
		}
	}
	for _, tc := range []struct {
		shape    func(scope) scope
		name     string
		want     int64
		transfer bool
		remove   bool
	}{
		{name: "rollback", transfer: false, shape: nil, remove: false, want: 1},
		{name: "commit", transfer: true, shape: nil, remove: false, want: 0},
		{name: "group rollback", transfer: false, shape: group, remove: false, want: 1},
		{name: "group update", transfer: true, shape: group, remove: false, want: 0},
		{name: "group delete", transfer: true, shape: group, remove: true, want: 0},
		{name: "join update", transfer: true, shape: joined, remove: false, want: 0},
		{name: "join delete", transfer: true, shape: joined, remove: true, want: 0},
		{name: "literal owner", transfer: true, shape: guarded(s.ProductID.Eq(a.ID)), remove: false, want: 0},
		{name: "expression owner", transfer: true, shape: guarded(arel.ColumnOf(s.ProductID).Expr().Eq(a.ID)), remove: false, want: 0},
		{name: "expression range", transfer: true, shape: guarded(arel.ColumnOf(s.ProductID).Expr().Between(a.ID, a.ID)), remove: true, want: 0},
		{name: "expression list", transfer: true, shape: guarded(arel.ColumnOf(s.ProductID).Expr().In(a.ID, c.ID)), remove: false, want: 0},
		{name: "expression bound", transfer: true, shape: guarded(arel.ColumnOf(s.ProductID).Expr().EqExpr(arel.Bind[*inv.Subscriber](a.ID))), remove: true, want: 0},
		{name: "owner list", transfer: true, shape: guarded(s.ProductID.In(a.ID, c.ID)), remove: false, want: 0},
		{name: "exclude new owner", transfer: true, shape: guarded(s.ProductID.NotIn(b.ID)), remove: true, want: 0},
		{name: "owner alternatives", transfer: true, shape: guarded(s.ProductID.Eq(a.ID).Or(s.ProductID.Eq(c.ID))), remove: false, want: 0},
		{name: "negated owner", transfer: true, shape: guarded(s.ProductID.Eq(b.ID).Not()), remove: false, want: 0},
		{name: "owner range", transfer: true, shape: guarded(s.ProductID.Lt(b.ID)), remove: false, want: 0},
		{name: "owner between", transfer: true, shape: guarded(s.ProductID.Between(a.ID, a.ID)), remove: false, want: 0},
		{name: "still allowed", transfer: true, shape: guarded(s.ProductID.In(a.ID, b.ID)), remove: false, want: 1},
		// Negative control. The old snapshot can still list the subscriber's
		// ID after transfer. An ID alone cannot authorize the edit.
		{name: "snapshot", transfer: true, shape: func(q scope) scope { return record.RelationOf(s.Collection).Where(s.ID.InQuery(s.ID.SelectFrom(q))) }, remove: false, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := tc.name + "@example.org"
			after := "edited-" + before
			sub, err := inv.Subscribers.Create(ctx, records, s.ProductID.Set(a.ID), s.Email.Set(before))
			check(t, err)
			scoped := p.Subscribers.For(&a).Where(s.ID.Eq(sub.ID))
			if tc.shape != nil {
				scoped = tc.shape(scoped)
			}
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.RollbackContext(ctx, t, tx)
			_, err = inv.Subscribers.Update(ctx, pg.Wrap(tx), sub.ID, s.ProductID.Set(b.ID))
			check(t, err)
			type result struct {
				err error
				n   int64
			}
			done := make(chan result, 1)
			go func() {
				if tc.remove {
					n, e := scoped.DeleteAll(ctx, pg.Wrap(other))
					done <- result{n: n, err: e}
					return
				}
				n, e := scoped.UpdateAll(ctx, pg.Wrap(other), s.Email.Set(after))
				done <- result{n: n, err: e}
			}()
			testdb.WaitForBlock(t, ctx, tx, pid, done)
			owner := a.ID
			if tc.transfer {
				check(t, tx.Commit(ctx))
				owner = b.ID
			} else {
				check(t, tx.Rollback(ctx))
			}
			got := <-done
			check(t, got.err)
			saved, err := inv.Subscribers.Find(ctx, records, sub.ID)
			check(t, err)
			wantEmail := before
			if tc.want == 1 {
				wantEmail = after
			}
			if got.n != tc.want || saved.ProductID != owner || saved.Email != wantEmail {
				t.Fatalf("wrote %d, saved %+v", got.n, saved)
			}
		})
	}
}

// A named conflict target leaves unrelated violations visible. Recover
// inside a savepoint, then use the fallback row in the outer transaction.
func TestSubscriberLookupSavepoint(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	p, s := inv.Products, inv.Subscribers
	var id int64
	var events []string
	err := pg.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		product, err := p.Create(ctx, pg.Wrap(tx), p.Name.Set("Tea"))
		if err != nil {
			return err
		}
		lookup := func(email string) record.Lookup[inv.Subscriber] {
			match := p.Subscribers.For(&product).Where(s.Email.Eq(email)).CreateWith(s.Token.Set("taken"))
			return record.Lookup[inv.Subscriber]{Match: match, UniqueIndex: "subscribers_product_id_email_key"}
		}
		first, created, err := s.FindOrCreate(ctx, pg.Wrap(tx), lookup("first@example.org"))
		if err != nil || !created {
			t.Fatal(first, created, err)
		}
		id = first.ID
		check(t, pg.AfterCommit(tx, func() { events = append(events, "commit") }))
		err = pg.TransactionFunc(ctx, tx, func(sp pgx.Tx) error {
			check(t, pg.AfterRollback(sp, func() { events = append(events, "rollback") }))
			_, _, createOrFindErr := s.CreateOrFind(ctx, pg.Wrap(sp), lookup("other@example.org"))
			return createOrFindErr
		})
		if !pg.Constraint(err, pg.UniqueViolation, "subscribers_token_key") {
			t.Fatal(err)
		}
		existing, created, err := s.CreateOrFind(ctx, pg.Wrap(tx), lookup("first@example.org"))
		if err != nil || created || existing.ID != id {
			t.Fatal(existing, created, err)
		}
		existing.Token = "rotated"
		_, err = s.Save(ctx, pg.Wrap(tx), existing)
		return err
	})
	check(t, err)
	saved, err := s.Find(ctx, pg.Wrap(db), id)
	check(t, err)
	if saved.Token != "rotated" || !slices.Equal(events, []string{"rollback", "commit"}) {
		t.Fatal(saved, events)
	}
}

func TestScopedSubscriberSave(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	records := pg.Wrap(db)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	other, err := pgx.ConnectConfig(ctx, db.Config().Copy())
	check(t, err)
	defer testcases.CloseContext(t, other)
	p, s := inv.Products, inv.Subscribers
	a, err := p.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)
	b, err := p.Create(ctx, records, p.Name.Set("Coffee"))
	check(t, err)
	subscribers := p.Subscribers.For(&a)
	draft := s.New()
	draft.ProductID, draft.Email = b.ID, "draft@example.org"
	child, err := subscribers.Save(ctx, records, draft)
	check(t, err)
	if child.ProductID != a.ID || draft.ProductID != b.ID {
		t.Fatal("owner must supply the stored key without mutating the draft")
	}
	child.ProductID = b.ID
	if _, saveErr := subscribers.Save(ctx, records, child); saveErr == nil {
		t.Fatal("accepted a transfer on an existing record")
	}
	stored, err := s.Find(ctx, records, child.ID)
	check(t, err)
	if stored.ProductID != a.ID {
		t.Fatal("lost owner", stored.ProductID)
	}
	row, err := subscribers.Create(ctx, records, s.Email.Set("before@example.org"))
	check(t, err)
	if row.ProductID != a.ID {
		t.Fatal(row)
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.RollbackContext(ctx, t, tx)
	_, err = s.Update(ctx, pg.Wrap(tx), row.ID, s.ProductID.Set(b.ID))
	check(t, err)
	row.Email = "after@example.org"
	done := make(chan error, 1)
	go func() { _, saveErr := subscribers.Save(ctx, pg.Wrap(other), row); done <- saveErr }()
	testdb.WaitForBlock(t, ctx, tx, other.PgConn().PID(), done)
	check(t, tx.Commit(ctx))
	if doneErr := <-done; !errors.Is(doneErr, sql.ErrNoRows) {
		t.Fatal(doneErr)
	}
	moved, err := s.Find(ctx, records, row.ID)
	check(t, err)
	if moved.ProductID != b.ID || moved.Email != "before@example.org" {
		t.Fatal(moved)
	}
}
