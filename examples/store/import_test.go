package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// A subscriber token stays unique across products. Creation defaults
// alone do not constrain the row found through that unique index.
func TestSubscriberImport(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"global", "email-only", "guarded", "owner-key"} {
		t.Run(mode, func(t *testing.T) {
			ctx, db := t.Context(), storeDB(t)
			p, s := inv.Products, inv.Subscribers
			a, err := inv.Products.Create(ctx, pg.Wrap(db), p.Name.Set("Tea"))
			check(t, err)
			b, err := inv.Products.Create(ctx, pg.Wrap(db), p.Name.Set("Coffee"))
			check(t, err)
			scope := p.Subscribers.For(&a)
			original, err := scope.Create(ctx, pg.Wrap(db), s.Email.Set("old@example.org"), s.Token.Set("moved"))
			check(t, err)
			batch := []record.Row[inv.Subscriber]{
				{s.Email.Set("new@example.org"), s.Token.Set("fresh")},
				{s.Email.Set("edit@example.org"), s.Token.Set(original.Token)},
			}
			opts := record.UpsertOptions[inv.Subscriber]{CreateFrom: scope, UniqueIndex: "subscribers_token_key"}
			switch mode {
			case "guarded":
				opts.UpdateWhere = []record.Predicate[inv.Subscriber]{s.ProductID.Eq(a.ID)}
				fallthrough
			case "email-only":
				opts.UpdateOnly = record.Targets[inv.Subscriber]{s.Email}
			case "owner-key":
				opts.UniqueIndex = "subscribers_product_id_email_key"
				batch[1] = record.Row[inv.Subscriber]{s.Email.Set(original.Email), s.Token.Set("replacement")}
			}

			hold, err := db.Begin(ctx)
			check(t, err)
			defer testdb.Rollback(t, hold)
			_, err = inv.Subscribers.Update(ctx, pg.Wrap(hold), original.ID, s.ProductID.Set(b.ID))
			check(t, err)
			tokens, err := blockedImport(t, hold, batch, opts)
			want := []string{"fresh", "moved"}
			if mode == "guarded" {
				if !errors.Is(err, record.ErrStale) {
					t.Fatal(err)
				}
				want = want[:1]
			} else {
				check(t, err)
				if mode == "owner-key" {
					want[1] = "replacement"
				}
			}
			if !slices.Equal(tokens, want) {
				t.Fatalf("returned %v, want %v", tokens, want)
			}
			saved, err := inv.Subscribers.Find(ctx, pg.Wrap(db), original.ID)
			check(t, err)
			n, err := scope.Count(ctx, pg.Wrap(db))
			check(t, err)
			wantOwner, wantEmail, wantCount := b.ID, original.Email, int64(2)
			switch mode {
			case "global":
				wantOwner, wantEmail = a.ID, "edit@example.org"
			case "email-only":
				wantEmail, wantCount = "edit@example.org", 1
			case "guarded":
				wantCount = 0
			case "owner-key":
				replacement, err := scope.Where(s.Email.Eq(original.Email)).Sole(ctx, pg.Wrap(db))
				check(t, err)
				if replacement.ID == original.ID || replacement.Token != "replacement" {
					t.Fatal(replacement)
				}
			}
			if saved.ProductID != wantOwner || saved.Email != wantEmail || n != wantCount {
				t.Fatal(saved, n)
			}
		})
	}
}

// Wait until the upsert actually blocks on the transfer before committing
// it. Keep the statement's RETURNING values for inspection even on rollback.
func blockedImport(t *testing.T, hold pgx.Tx, batch []record.Row[inv.Subscriber], opts record.UpsertOptions[inv.Subscriber]) ([]string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	other, err := pgx.ConnectConfig(ctx, hold.Conn().Config().Copy())
	check(t, err)
	defer testcases.CloseContext(t, other)
	pid := other.PgConn().PID()
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	done := make(chan error, 1)
	var tokens []string
	workers.Go(func() {
		done <- pg.TransactionFunc(ctx, other, func(tx pgx.Tx) error {
			rows, upsertAllErr := inv.Subscribers.UpsertAll(ctx, pg.Wrap(tx), batch, opts)
			if upsertAllErr != nil {
				return upsertAllErr
			}
			for _, row := range rows {
				tokens = append(tokens, row.Token)
			}
			if len(rows) != len(batch) {
				return record.ErrStale
			}
			return nil
		})
	})
	testdb.WaitForBlock(t, ctx, hold, pid, done)
	check(t, hold.Commit(ctx))
	err = <-done
	slices.Sort(tokens)
	return tokens, err
}

func TestRailsSubscriberImport(t *testing.T) {
	railsSubscribers(t, storeDB(t), "import.rb")
}

func TestSubscriberToken(t *testing.T) {
	t.Parallel()
	ctx, records := t.Context(), pg.Wrap(storeDB(t))
	p, err := inv.Products.Create(ctx, records, inv.Products.Name.Set("Tea"))
	check(t, err)
	subs := inv.Products.Subscribers.For(&p)
	s := inv.Subscribers
	first, err := subs.Create(ctx, records, s.Email.Set("first@example.org"), s.Token.Set("supplied"))
	check(t, err)
	if first.Token != "supplied" {
		t.Fatal("token replaced")
	}
	_, err = subs.Create(ctx, records, s.Email.Set("second@example.org"), s.Token.Set(first.Token))
	if !pg.Constraint(err, pg.UniqueViolation, "subscribers_token_key") {
		t.Fatal(err)
	}
	got, err := inv.Unsubscribe(ctx, records, first.Token)
	if err != nil || got != p.ID {
		t.Fatal(got, err)
	}
	if _, err := inv.Unsubscribe(ctx, records, first.Token); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestRailsSubscriberToken(t *testing.T) {
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	out := railsSubscribers(t, db, "subscriber_token.rb")
	var tokens struct {
		Previous, Current string
		Product           int64
	}
	check(t, json.Unmarshal(out, &tokens))
	if _, err := inv.Unsubscribe(ctx, records, tokens.Previous); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	got, err := inv.Unsubscribe(ctx, records, tokens.Current)
	if err != nil || got != tokens.Product {
		t.Fatal(got, err)
	}
}

func railsSubscribers(t *testing.T, db *pgx.Conn, script string) []byte {
	t.Helper()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/"+script)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return out
}
