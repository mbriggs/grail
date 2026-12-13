package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	inv "grail/examples/store/inventory"
	"grail/record"
)

func TestSubscriberLookup(t *testing.T) {
	ctx, db := t.Context(), storeDB(t)
	p, s := inv.Products, inv.Subscribers
	product, err := inv.CreateProduct(ctx, db, p.Name.Set("Tea"))
	check(t, err)
	match := p.Subscribers.For(product).Where(s.Email.Eq("a@example.org"))
	lookup := record.Lookup[inv.Subscriber]{Match: match.CreateWith(s.Token.Set("first"), s.Email.Set("ignored")), UniqueIndex: "subscribers_product_id_email_key"}
	a, created, err := inv.FindOrCreateSubscriber(ctx, db, lookup)
	check(t, err)
	if !created || a.Token != "first" || a.Email != "a@example.org" || a.CreatedAt.IsZero() {
		t.Fatal(a, created)
	}
	lookup.Match = match.CreateWith(s.Token.Set("second"))
	for _, find := range []func(context.Context, record.DB, record.Lookup[inv.Subscriber]) (inv.Subscriber, bool, error){inv.FindOrCreateSubscriber, inv.CreateOrFindSubscriber} {
		existing, created, err := find(ctx, db, lookup)
		check(t, err)
		if created || existing.Token != "first" || existing.ID != a.ID {
			t.Fatal(existing, created)
		}
	}
	// A match on a subset of the key attributes is insufficient.
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(ctx)
	lookup.Match = match.Where(s.Token.Eq("wrong"))
	if _, created, err := inv.CreateOrFindSubscriber(ctx, tx, lookup); created || !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(created, err)
	}
	_, err = inv.FindSubscriber(ctx, tx, a.ID)
	check(t, err)
	check(t, tx.Rollback(ctx))
	lookup.Match = p.Subscribers.For(product).Where(s.Email.Eq("b@example.org")).CreateWith(s.Token.Set(a.Token))
	if _, _, err := inv.CreateOrFindSubscriber(ctx, db, lookup); !record.Constraint(err, record.UniqueViolation, "subscribers_token_key") {
		t.Fatal(err)
	}
	lookup.UniqueIndex = ""
	if _, _, err := inv.CreateOrFindSubscriber(ctx, db, lookup); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	check(t, inv.Subscribe(ctx, db, product.ID, " A@example.org "))
	n, err := s.Count(ctx, db)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
}

func TestConcurrentFindOrCreate(t *testing.T) {
	db := storeDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	other, err := pgx.ConnectConfig(ctx, db.Config().Copy())
	check(t, err)
	defer other.Close(context.Background())
	product, err := inv.CreateProduct(ctx, db, inv.Products.Name.Set("Tea"))
	check(t, err)
	lookup := record.Lookup[inv.Subscriber]{Match: inv.Products.Subscribers.For(product).Where(inv.Subscribers.Email.Eq("race@example.org"))}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(ctx)
	first, created, err := inv.CreateOrFindSubscriber(ctx, tx, lookup)
	check(t, err)
	if !created {
		t.Fatal(first)
	}
	contender, err := other.Begin(ctx)
	check(t, err)
	type result struct {
		row     inv.Subscriber
		created bool
		err     error
	}
	done := make(chan result, 1)
	stopped := make(chan struct{})
	defer func() { cancel(); <-stopped }()
	pid := int32(other.PgConn().PID())
	go func() {
		defer close(stopped)
		r, c, e := inv.FindOrCreateSubscriber(ctx, contender, lookup)
		done <- result{r, c, e}
	}()
	// The contender's SELECT missed the uncommitted row. Wait for its INSERT
	// to reach the database before releasing the unique index conflict.
	for {
		var waiting bool
		check(t, tx.QueryRow(ctx, "SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))", pid).Scan(&waiting))
		if waiting {
			break
		}
		select {
		case early := <-done:
			t.Fatal("contender returned early", early)
		case <-time.After(time.Millisecond):
		}
	}
	check(t, tx.Commit(ctx))
	got := <-done
	defer contender.Rollback(ctx)
	check(t, got.err)
	if got.created || got.row.ID != first.ID || got.row.Token != first.Token {
		t.Fatal(got)
	}
	_, err = inv.Subscribers.Where(inv.Subscribers.ID.Eq(first.ID)).ForUpdate().NoWait().Take(ctx, db)
	var pgerr *pgconn.PgError
	if !errors.As(err, &pgerr) || pgerr.Code != "55P03" {
		t.Fatal("fallback did not hold the row lock", err)
	}
	check(t, contender.Commit(ctx))
}
