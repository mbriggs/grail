package arel_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestGroupedParameterIdentity(t *testing.T) {
	ctx := t.Context()
	db, _, base := fixture(t)
	_, err := db.Exec(ctx, "ALTER TABLE items ADD COLUMN published_at timestamptz")
	must(t, err)
	key := arel.Bind[item](int32(2))
	shifted := group.Expr().AddExpr(key)
	stamp := arel.Column[item, time.Time]("published_at").Coalesce(sqlcore.TimestampValue[item](time.Unix(100, 0).UTC()))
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
	q := sqlcore.WhereAssociationKey(arel.From[item]("", "items"), "", []string{"team"}, []arel.Argument{owner}, []string{"team"}).GroupBy(id)
	scope, err := sqlcore.GroupedWriteScope(q, []string{"id"}, nil)
	must(t, err)
	stmt, err := sqlcore.FilteredUpdate(scope, score.Set(10))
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
	defer testcases.Close(t, db)
	_, err = db.ExecContext(ctx, `CREATE TABLE teams (id INTEGER PRIMARY KEY);
		CREATE TABLE items (id INTEGER PRIMARY KEY, team INTEGER, score INTEGER);
		INSERT INTO teams VALUES (10), (11);
		INSERT INTO items VALUES (1,10,0), (2,11,0);`)
	must(t, err)
	ref := sqlcore.References[item]("teams", []string{"id"}, []string{"team"}, []arel.Argument{arel.Arg("", "", int32(10))})
	q := arel.From[item]("", "items").Where(ref).GroupBy(id)
	scope, err := sqlcore.GroupedWriteScope(q, []string{"id"}, nil)
	must(t, err)
	stmt, err := sqlcore.FilteredUpdate(scope, score.Set(42))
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

func TestGroupedExpressionRechecks(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	day := sqlcore.SQLiteDateColumn[item]("day")
	owner := group.Expr()
	other := arel.Ref[item]("other", group)
	// Count only the outer condition. A joined alias cannot appear there,
	// even as the right operand of a comparison on a base column.
	for name, tc := range map[string]struct {
		p       arel.Predicate[item]
		recheck bool
		binds   int
	}{
		"columns":      {owner.EqExpr(score), true, 0},
		"bound":        {owner.EqExpr(arel.Bind[item](int32(7))), true, 1},
		"key":          {sqlcore.ColumnEqualKey[item]("team", arel.Arg("pg_catalog", "int4", int32(7))), true, 1},
		"date":         {day.Expr().Between(at, at), true, 2},
		"alternatives": {owner.IsNull().Or(owner.NotIn(7, 8)), true, 2},
		"derived":      {owner.Add(1).Eq(7), false, 2},
		"joined":       {owner.IsNotDistinctFromExpr(other), false, 0},
		"mixed":        {owner.Eq(7).Or(other.Eq(8)), false, 2},
	} {
		t.Run(name, func(t *testing.T) {
			base := arel.From[item]("", "items")
			q := base.Join(arel.JoinOn[item](base.As("other"))).Where(tc.p).GroupBy(id)
			scope, err := sqlcore.GroupedWriteScope(q, []string{"id"}, nil)
			must(t, err)
			for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
				sql, args, err := scope.BuildFor(d)
				must(t, err)
				_, outer, ok := strings.Cut(sql, `GROUP BY "items"."id")`)
				if !ok || (outer != "") != tc.recheck || strings.Contains(outer, `"other".`) || len(args) != tc.binds {
					t.Errorf("%s %v", sql, args)
				}
			}
		})
	}
}
