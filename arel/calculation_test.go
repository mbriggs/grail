package arel_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record"
)

func TestCalculationSQL(t *testing.T) {
	id := arel.NumericColumn[post, int64, int64, float64]("id")
	score := arel.NumericColumn[post, int32, int64, float64]("score")
	q := arel.From[post]("", "posts").Where(id.Gt(3)).Order(id.Desc())
	text, args, err := arel.CountOf(q.Limit(2), score).BuildFor(arel.SQLite)
	if err != nil || text != `SELECT COUNT("counted"."value") FROM (SELECT "posts"."score" AS "value" FROM "posts" WHERE "posts"."id" > ?1 ORDER BY "posts"."id" DESC LIMIT ?2) AS "counted"` || !reflect.DeepEqual(args, []any{int64(3), 2}) {
		t.Fatal(text, args, err)
	}
	text, args, err = arel.Sum(q.Distinct(), score).Build()
	if err != nil || text != `SELECT COALESCE(SUM(DISTINCT "posts"."score"), 0) FROM "posts" WHERE "posts"."id" > $1` || !reflect.DeepEqual(args, []any{int64(3)}) {
		t.Fatal(text, args, err)
	}
	text, args, err = q.Where(id.Expr().GtExpr(arel.Scalar[post](arel.Sum(q, score)))).Build()
	if err != nil || !strings.Contains(text, `(SELECT COALESCE(SUM("posts"."score"), 0) FROM "posts" WHERE "posts"."id" > $1) ORDER BY "posts"."id" DESC`) {
		t.Fatal(text, args, err)
	}
}

func TestInvalidCalculation(t *testing.T) {
	score := arel.NumericColumn[post, int32, int64, float64]("score")
	q := arel.From[post]("", "posts")
	for _, src := range []arel.Select[post]{q.GroupBy(score), q.DistinctOn(score), q.Offset(-1), q.ForUpdate()} {
		if sql, _, err := arel.Average(src, score).Build(); err == nil || sql != "" {
			t.Fatal(sql, err)
		}
		if sql, _, err := arel.CountOf(src.Limit(1), score).Build(); err == nil || sql != "" {
			t.Fatal(sql, err)
		}
	}
	if n, err := record.RelationOf(record.NewTable(record.Definition[post]{Name: "posts", Columns: []string{"id"}, Dest: func(*post) []any { return []any{new(int64)} }}).Collection).Limit(0).Count(t.Context(), nil); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestLimitedCount(t *testing.T) {
	id := arel.NumericColumn[post, int64, int64, float64]("id")
	base := arel.From[post]("", "posts").Where(id.Gt(7)).Offset(3)
	for _, limit := range []int{0, 1, 2, 100} {
		q := base.Limit(limit)
		sql, args, err := sqlcore.LimitedCount(q, 2).Build()
		if err != nil || sql != `SELECT count(*) FROM (SELECT * FROM "posts" WHERE "posts"."id" > $1 LIMIT $2 OFFSET $3) AS counted` || !reflect.DeepEqual(args, []any{int64(7), min(limit, 2), 3}) {
			t.Fatal(sql, args, err)
		}
		_, args, err = q.Build()
		if err != nil || args[1] != limit {
			t.Fatal("changed original page", args, err)
		}
	}
	for _, p := range []arel.Projection[int64]{sqlcore.LimitedCount(base, -1), sqlcore.LimitedCount(base.Limit(-1), 2), sqlcore.LimitedCount(base.Offset(-1), 2)} {
		if _, _, err := p.Build(); err == nil {
			t.Fatal("negative bound accepted")
		}
	}
}

func TestCardinalityOrder(t *testing.T) {
	base := arel.From[item]("", "items")
	q := base.Where(id.Gt(0)).Order(score.Expr().AddExpr(arel.Bind[item](int32(9))).Asc()).Limit(2).Offset(1)
	for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		for _, build := range []func(arel.Dialect) (string, []any, error){
			q.BuildCountFor, q.BuildExistsFor, sqlcore.LimitedCount(q, 2).BuildFor,
			base.Where(arel.Exists[item](q)).BuildFor,
		} {
			query, args, err := build(d)
			if err != nil || strings.Contains(query, "ORDER BY") || !reflect.DeepEqual(args, []any{int32(0), 2, 1}) {
				t.Fatal(query, args, err)
			}
		}
		for _, build := range []func(arel.Dialect) (string, []any, error){q.BuildFor, arel.CountOf(q, score).BuildFor} {
			query, args, err := build(d)
			if err != nil || !strings.Contains(query, "ORDER BY") || len(args) != 4 {
				t.Fatal(query, args, err)
			}
		}
	}
}

func TestGroupCountProjection(t *testing.T) {
	q := arel.From[item]("", "items").GroupBy(group)
	for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		for _, invalid := range []arel.Select[item]{sqlcore.ProjectRecord(q, []arel.Term[item]{id, nil}), sqlcore.ProjectRecord(q, []arel.Term[item]{id}).Project(nil), sqlcore.ProjectRecord(q, []arel.Term[item]{id}).GroupBy(nil)} {
			if sql, _, err := invalid.BuildCountFor(d); err == nil || sql != "" {
				t.Fatal("lost invalid operand", sql, err)
			}
		}
	}
}

func TestIntervalCalculation(t *testing.T) {
	term := arel.Interval[post, pgtype.Interval]{Ordered: arel.Ordered[post, pgtype.Interval]{Column: "term"}}
	q := arel.From[post]("", "posts")
	for _, scope := range []arel.Select[post]{q, q.Distinct()} {
		sum := arel.Sum(scope, term)
		avg := arel.Average(scope, term)
		if _, _, err := sum.BuildFor(arel.SQLite); err == nil {
			t.Fatal("SQLite accepted an interval sum")
		}
		if _, _, err := avg.BuildFor(arel.SQLite); err == nil {
			t.Fatal("SQLite accepted an interval average")
		}
	}
	empty := arel.Sum(q.Limit(0), term)
	v, err := record.Pick(t.Context(), nil, empty)
	if err != nil || v != (pgtype.Interval{Valid: true}) {
		t.Fatal(v, err)
	}
	// The same empty sum nested in a larger query needs a typed SQL zero.
	sql, _, err := q.Project(arel.Scalar[post](empty)).Build()
	if err != nil || !strings.Contains(sql, "INTERVAL '0'") {
		t.Fatal(sql, err)
	}
}

func TestExpressionCount(t *testing.T) {
	col := arel.Column[post, string]("body")
	text, args, err := arel.From[post]("", "posts").Project(col.Expr().Count()).Build()
	if err != nil || text != `SELECT COUNT("posts"."body") FROM "posts"` || len(args) != 0 {
		t.Fatal(text, args, err)
	}
}
