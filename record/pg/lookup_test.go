package pg_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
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

type lookupCounter struct {
	record.DB
	calls int
}

func (c *lookupCounter) Query(ctx context.Context, query string, args ...any) (record.Rows, error) {
	c.calls++
	return c.DB.Query(ctx, query, args...)
}

// Count statements to distinguish an insert from a successful fallback.
func TestLookupReturning(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		db := pgdb.Open(testdb.Postgres(t))
		checkLookupReturning(t, db, arel.PostgreSQL)
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		checkLookupReturning(t, sqlite.Wrap(db), arel.SQLite)
	})
}

func checkLookupReturning(t *testing.T, db record.DB, dialect arel.Dialect) {
	ctx := t.Context()
	if _, err := db.Exec(ctx, "CREATE TABLE items(code text PRIMARY KEY, note text NOT NULL DEFAULT 'stored')"); err != nil {
		t.Fatal(err)
	}
	type item struct{ code, note string }
	counted := &lookupCounter{DB: db}
	table := record.NewTable(record.Definition[item]{Dialect: dialect, Name: "items", Columns: []string{"code", "note"}, Keys: []string{"code"}, Writable: []string{"code", "note"}, Dest: func(v *item) []any { return []any{&v.code, &v.note} }})
	store := record.AssociationStore(table)
	for _, readFirst := range []bool{false, true} {
		find, first, repeat := store.CreateOrFind, 1, 2
		key := "insert"
		if readFirst {
			find, first, repeat = store.FindOrCreate, 2, 1
			key = "read"
		}
		lookup := record.Lookup[item]{Match: store.Table().Where(arel.Column[*item, string]("code").Eq(key))}
		for i, want := range []int{first, repeat} {
			counted.calls = 0
			got, created, err := find(ctx, counted, lookup)
			if err != nil || created != (i == 0) || got != (item{key, "stored"}) || counted.calls != want {
				t.Errorf("%s attempt %d: got %+v created=%t err=%v statements=%d want %d", key, i, got, created, err, counted.calls, want)
			}
		}
	}
}
