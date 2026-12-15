package arel_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
)

func TestDialectTraversal(t *testing.T) {
	posts := arel.From[post]("", "posts")
	id := arel.Column[post, int64]("id")
	v := arel.Bind[post](int64(4))
	q := posts.Where(id.Expr().EqExpr(v), id.InQuery(id.SelectFrom(posts.Where(id.Expr().GtExpr(v))))).Offset(1)
	sql, args, err := q.BuildFor(arel.SQLite)
	if err != nil || sql != `SELECT * FROM "posts" WHERE "posts"."id" = ?1 AND "posts"."id" IN (SELECT "posts"."id" FROM "posts" WHERE "posts"."id" > ?1) LIMIT -1 OFFSET ?2` || !reflect.DeepEqual(args, []any{int64(4), 1}) {
		t.Fatal(sql, args, err)
	}
	pg, _, err := q.BuildFor(arel.PostgreSQL)
	if err != nil || pg != `SELECT * FROM "posts" WHERE "posts"."id" = $1::bigint AND "posts"."id" IN (SELECT "posts"."id" FROM "posts" WHERE "posts"."id" > $1::bigint) OFFSET $2` {
		t.Fatal(pg, err)
	}
	for _, bad := range []arel.Select[post]{posts.ForUpdate(), posts.DistinctOn(id), posts.Where(id.InQuery(id.SelectFrom(posts.ForShare()))), posts.Where(arel.TextColumn[post]("title").ILike("a%"))} {
		if text, _, err := bad.BuildFor(arel.SQLite); err == nil || text != "" {
			t.Fatalf("unexpected SQLite SQL %q", text)
		}
	}
}

func TestNativeExpressionBoundaries(t *testing.T) {
	q := arel.From[post]("", "posts")
	glob := arel.SQLiteTextColumn[post]("title").Glob("a*")
	if text, _, err := q.Where(arel.Exists[post](q.Where(glob))).Build(); err == nil || text != "" {
		t.Fatal(text, err)
	}
	if _, _, err := q.Where(glob).BuildFor(arel.SQLite); err != nil {
		t.Fatal(err)
	}
	for _, native := range []arel.Select[post]{
		q.Project(arel.BindAs[post]("pg_catalog", "int8", 1)),
		q.Where(arel.TextColumn[post]("title").Search("english", "foo")),
		q.Where(arel.JSONB[post, string]{Column: "meta"}.HasKey("x")),
		q.Project(arel.JSONB[post, string]{Column: "meta"}.TextAt("name")),
	} {
		if _, _, err := native.Build(); err != nil {
			t.Fatal(err)
		}
		if text, _, err := q.Where(arel.Exists[post](native)).BuildFor(arel.SQLite); err == nil || text != "" {
			t.Fatal(text, err)
		}
	}
}

func TestSQLiteTimestampBindings(t *testing.T) {
	at := time.Date(2025, 1, 1, 0, 0, 0, 123456789, time.FixedZone("east", 9*3600))
	var absent *time.Time
	q := arel.From[post]("", "posts").Project(
		arel.Bind[post](at).As("direct"),
		arel.Bind[post](&at).As("pointer"),
		arel.Bind[post](absent).As("absent"),
		arel.TimestampValue[post](at).As("explicit"),
	)
	const utc = "2024-12-31 15:00:00.123456789"
	_, args, err := q.BuildFor(arel.SQLite)
	if err != nil || !reflect.DeepEqual(args, []any{utc, utc, nil, utc}) {
		t.Fatal(args, err)
	}
	_, args, err = q.BuildFor(arel.PostgreSQL)
	if err != nil || !reflect.DeepEqual(args, []any{at, &at, absent, at}) {
		t.Fatal(args, err)
	}
}
