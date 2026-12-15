package record_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

func TestLookupScopeValidation(t *testing.T) {
	s := record.NewStore[book]("", "books", nil, []string{"title", "id"}, nil)
	q := s.Table()
	title := arel.TextColumn[*book]("title")
	id := arel.Column[*book, int]("id")
	byID := q.Where(id.Eq(1))
	for _, match := range []arel.Source[*book]{
		nil, q, q.CreateWith(title.Set("title")), byID.Limit(1), byID.Offset(2), byID.ForUpdate(), byID.Distinct(), byID.Where(id.Eq(2)),
		q.Where(id.Eq(1).And(title.Like("x%"))), q.Where(title.Like("x%").And(id.Eq(1))), q.Where(id.Eq(1).Or(id.Eq(2))),
		q.Where(title.Eq("x").Not()), q.Where(title.Lower().Eq("x")), q.Where(id.Eq(1).And(id.Eq(2))),
		byID.Join(arel.Cross[*book](q)), arel.From[*book]("", "other").Where(id.Eq(1)),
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

func TestLookupFailures(t *testing.T) {
	type item struct{ code string }
	failure := errors.New("database failure")
	for _, tc := range []struct {
		name    string
		results []error
	}{
		{"read error", []error{failure}},
		{"insert error", []error{sql.ErrNoRows, failure}},
		{"fallback error", []error{sql.ErrNoRows, sql.ErrNoRows, failure}},
		{"deleted winner", []error{sql.ErrNoRows, sql.ErrNoRows, sql.ErrNoRows}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			scan := func(context.Context, int, arel.Statement) (item, error) {
				if calls == len(tc.results) {
					t.Fatal("unexpected retry")
				}
				calls++
				return item{}, tc.results[calls-1]
			}
			store := record.NewStoreFor("", "items", nil, []string{"code"}, nil, scan, arel.ClockTimestamp[*item]())
			match := store.Table().Where(arel.Column[*item, string]("code").Eq("key"))
			_, created, err := store.FindOrCreate(t.Context(), 0, record.Lookup[item]{Match: match})
			if created || calls != len(tc.results) || !errors.Is(err, tc.results[len(tc.results)-1]) {
				t.Fatal(calls, created, err)
			}
		})
	}
}

// A custom StoreFor scanner executes exactly the supplied statement.
// Count statements to distinguish an insert from a successful fallback.
func TestLookupReturning(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		db := stdlib.OpenDBFromPool(testdb.Postgres(t))
		defer db.Close()
		checkLookupReturning(t, db, arel.PostgreSQL)
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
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
	store := record.NewStoreFor("", "items", []string{"code"}, []string{"code", "note"}, nil, scan, arel.ClockTimestamp[*item]())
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
