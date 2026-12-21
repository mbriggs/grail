package pg_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/internal/core"
)

func TestLookupScopeValidation(t *testing.T) {
	s := pgStore[book]("", "books", nil, []string{"title", "id"}, nil)
	q := s.Table()
	title := arel.TextColumn[*book]("title")
	id := arel.Column[*book, int]("id")
	byID := q.Where(id.Eq(1))
	if statement, _, err := pgRelation[book]("", "books").ForShare().SQL(); err != nil || !strings.HasSuffix(statement, " FOR SHARE") {
		t.Fatalf("missing read lock: %q %v", statement, err)
	}
	for _, match := range []arel.Scope[*book]{
		nil, q, q.CreateWith(title.Set("title")), byID.Limit(1), byID.Offset(2), byID.ForUpdate(), byID.ForShare(), byID.Distinct(), byID.Where(id.Eq(2)),
		q.Where(id.Eq(1).And(title.Like("x%"))), q.Where(title.Like("x%").And(id.Eq(1))), q.Where(id.Eq(1).Or(id.Eq(2))),
		q.Where(title.Eq("x").Not()), q.Where(title.Lower().Eq("x")), q.Where(id.Eq(1).And(id.Eq(2))),
		byID.Join(arel.JoinOn[*book](q)), arel.From[*book]("", "other").Where(id.Eq(1)),
	} {
		lookup := record.Lookup[book]{Match: match}
		if _, ok, err := s.FindOrCreate(t.Context(), nil, lookup); ok || err == nil {
			t.Fatal("invalid lookup accepted")
		}
		if _, ok, err := s.CreateOrFind(t.Context(), nil, lookup); ok || err == nil {
			t.Fatal("invalid lookup accepted")
		}
	}
	if _, _, err := s.FindOrCreate(t.Context(), nil, record.Lookup[book]{Match: byID, UniqueIndex: "missing"}); err == nil {
		t.Fatal("unknown index")
	}
}

// A custom StoreFor scanner executes exactly the supplied statement.
// Count statements to distinguish an insert from a successful fallback.
func TestLookupReturning(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		db := stdlib.OpenDBFromPool(testdb.Postgres(t))
		defer testcases.Close(t, db)
		checkLookupReturning(t, db, arel.PostgreSQL)
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		checkLookupReturning(t, db, arel.SQLite)
	})
}

func checkLookupReturning(t *testing.T, db *sql.DB, dialect arel.Dialect) {
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, "CREATE TABLE items(code text PRIMARY KEY, note text NOT NULL DEFAULT 'stored')"); err != nil {
		t.Fatal(err)
	}
	type item struct{ code, note string }
	var calls int
	scan := func(ctx context.Context, db *sql.DB, stmt arel.Statement) (item, error) {
		calls++
		var got item
		text, args, err := stmt.(interface {
			BuildFor(arel.Dialect) (string, []any, error)
		}).BuildFor(dialect)
		if err != nil {
			return got, err
		}
		err = db.QueryRowContext(ctx, text, args...).Scan(&got.code, &got.note)
		return got, err
	}
	store := core.NewStoreFor("", "items", []string{"code"}, []string{"code", "note"}, nil, scan, sqlcore.ClockTimestamp[*item]())
	for _, readFirst := range []bool{false, true} {
		find, first, repeat := store.CreateOrFind, 1, 2
		key := "insert"
		if readFirst {
			find, first, repeat = store.FindOrCreate, 2, 1
			key = "read"
		}
		lookup := record.Lookup[item]{Match: store.Table().Where(arel.Column[*item, string]("code").Eq(key))}
		for i, want := range []int{first, repeat} {
			calls = 0
			got, created, err := find(ctx, db, lookup)
			if err != nil || created != (i == 0) || got != (item{key, "stored"}) || calls != want {
				t.Errorf("%s attempt %d: got %+v created=%t err=%v statements=%d want %d", key, i, got, created, err, calls, want)
			}
		}
	}
}
