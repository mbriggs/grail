package arel_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"grail/arel"
)

func TestGroupedParameterIdentity(t *testing.T) {
	ctx := t.Context()
	db, _, base := fixture(t)
	_, err := db.Exec(ctx, "ALTER TABLE items ADD COLUMN published_at timestamptz")
	must(t, err)
	key := arel.KeyValue[item](arel.Arg("pg_catalog", "int4", int32(2)))
	shifted := arel.ColumnExpr[item]("team").AddExpr(key)
	stamp := arel.Column[item, time.Time]("published_at").Coalesce(arel.TimestampValue[item](time.Unix(100, 0).UTC()))
	for name, expr := range map[string]arel.Term[item]{"key": shifted, "timestamp": stamp} {
		t.Run(name, func(t *testing.T) {
			q := base.Project(expr, arel.Count[item]()).GroupBy(expr)
			sql, args, err := q.Build()
			must(t, err)
			rows, err := db.Query(ctx, sql, args...)
			must(t, err)
			defer rows.Close()
			var total int
			for rows.Next() {
				var value any
				var n int
				must(t, rows.Scan(&value, &n))
				total += n
			}
			must(t, rows.Err())
			if total != 3 || len(args) != 1 {
				t.Fatal(sql, args, total)
			}
		})
	}
}

func TestGroupedWriteSlots(t *testing.T) {
	owner := arel.Arg("pg_catalog", "int4", int32(10))
	q := arel.From[item]("", "items").WhereKey([]string{"team"}, []arel.Argument{owner}).GroupBy(id)
	scope, err := q.GroupedWriteScope([]string{"id"}, nil)
	must(t, err)
	stmt, err := scope.FilteredUpdate(score.Set(10))
	must(t, err)
	for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		sql, args, err := stmt.BuildFor(d)
		must(t, err)
		slot := "$2::\"pg_catalog\".\"int4\""
		if d == arel.SQLite {
			slot = "?2"
		}
		if strings.Count(sql, slot) != 2 || !slices.Equal(args, []any{int32(10), int32(10)}) {
			t.Errorf("%s %v", sql, args)
		}
	}
}

func TestSQLiteGroupedReference(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	must(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, `CREATE TABLE teams (id INTEGER PRIMARY KEY);
		CREATE TABLE items (id INTEGER PRIMARY KEY, team INTEGER, score INTEGER);
		INSERT INTO teams VALUES (10), (11);
		INSERT INTO items VALUES (1,10,0), (2,11,0);`)
	must(t, err)
	ref := arel.References[item]("teams", []string{"id"}, []string{"team"}, []arel.Argument{arel.Arg("", "", int32(10))})
	q := arel.From[item]("", "items").Where(ref).GroupBy(id)
	scope, err := q.GroupedWriteScope([]string{"id"}, nil)
	must(t, err)
	stmt, err := scope.FilteredUpdate(score.Set(42))
	must(t, err)
	query, args, err := stmt.BuildFor(arel.SQLite)
	must(t, err)
	_, err = db.ExecContext(ctx, query, args...)
	must(t, err)
	var first, second int
	must(t, db.QueryRowContext(ctx, "SELECT sum(score) FILTER (WHERE team=10), sum(score) FILTER (WHERE team=11) FROM items").Scan(&first, &second))
	if first != 42 || second != 0 || len(args) != 2 {
		t.Fatal(query, args, first, second)
	}
}
