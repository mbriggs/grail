package arel_test

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestEmptyGroup(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		db, _, q := fixture(t)
		checkEmptyGroup(t, q, arel.PostgreSQL, func(query string, args ...any) scalarRow {
			return db.QueryRow(t.Context(), query, args...)
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		must(t, err)
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		_, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY); INSERT INTO items VALUES(1),(2),(3)")
		must(t, err)
		checkEmptyGroup(t, arel.From[item]("", "items"), arel.SQLite, func(query string, args ...any) scalarRow {
			return db.QueryRowContext(t.Context(), query, args...)
		})
	})
}

type scalarRow interface{ Scan(...any) error }

func checkEmptyGroup(t *testing.T, q arel.Select[item], dialect arel.Dialect, row func(string, ...any) scalarRow) {
	// Count returned rows in the engine, bypassing both execution shortcuts
	// and the compiler's specialized count path.
	check := func(name string, query arel.Select[item], want int) {
		t.Helper()
		stmt, args, err := query.BuildFor(dialect)
		must(t, err)
		var got int
		must(t, row("SELECT count(*) FROM ("+stmt+") AS result", args...).Scan(&got))
		if got != want {
			t.Errorf("%s got %d rows, want %d: %s", name, got, want, stmt)
		}
	}
	check("left none", q.None().UnionAll(q), 3)
	check("right none", q.Except(q.None()), 3)
	walk := arel.From[item]("", "walk")
	check("empty recursive step", walk.WithRecursive(arel.Recursive("walk", q, walk.None())), 3)
	check("empty sum", q.Where(arel.Scalar[item](arel.Sum(q.None(), id)).Eq(0)), 3)
	check("empty count", q.Where(arel.Scalar[item](arel.CountOf(q.None(), id)).Eq(0)), 3)
	n := arel.Count[item]()
	base := q.Project(n.As("n")).Having(n.Eq(0))
	empty := base.None().Limit(1)
	check("direct", empty, 0)
	check("derived", arel.Derived(empty, "totals"), 0)
	check("cte", arel.From[item]("", "totals").With(arel.Named("totals", empty)), 0)
	check("join", q.Join(arel.Cross[item](empty.As("totals"))).Project(id), 0)
	check("scalar", q.Where(arel.Scalar[item](n.SelectFrom(empty)).IsNull()), 3)
	check("exists", q.Where(arel.Exists[item](empty)), 0)
	check("none before having", q.None().Having(n.Eq(0)).Project(n), 0)
	check("ordinary empty input", base.Where(id.Eq(99)), 1)
	if dialect == arel.PostgreSQL {
		check("grand total", q.None().GroupBy(arel.Rollup[item](id)).Project(n), 0)
		check("ordinary grand total", q.Where(id.Eq(99)).GroupBy(arel.Rollup[item](id)).Project(n), 1)
	}
}
