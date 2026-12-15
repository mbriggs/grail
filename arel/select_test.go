package arel_test

import (
	"reflect"
	"testing"

	"github.com/mbriggs/grail/arel"
)

type author struct{}
type post struct{}

func TestNestedQuery(t *testing.T) {
	id := arel.Ordered[author, int64]{Column: "id"}
	authorID := arel.Ordered[post, int64]{Column: "author_id"}
	title := arel.TextColumn[post]("title")
	ids := []int64{11, 12}
	users := arel.Function[author]("data", "active", arel.Arg("pg_catalog", "bool", true)).As("a").Where(id.In(ids...))
	ids[0] = 100
	posts := arel.Function[post]("data", "popular", arel.Arg("pg_catalog", "int8", 9)).As("p")
	query := posts.Where(title.ILike("a%").Or(authorID.InQuery(id.SelectFrom(users))).Not(), authorID.Between(2, 20)).
		Order(title.Asc()).Limit(5)
	sql, args, err := query.Build()
	must(t, err)
	const want = `SELECT * FROM "data"."popular"($1::"pg_catalog"."int8") AS "p" WHERE NOT (("p"."title" ILIKE $2 OR "p"."author_id" IN (SELECT "a"."id" FROM "data"."active"($3::"pg_catalog"."bool") AS "a" WHERE "a"."id" IN ($4, $5)))) AND "p"."author_id" BETWEEN $6 AND $7 ORDER BY "p"."title" ASC LIMIT $8`
	if sql != want || !reflect.DeepEqual(args, []any{9, "a%", true, int64(11), int64(12), int64(2), int64(20), 5}) {
		t.Fatalf("%s %#v", sql, args)
	}
}

func TestJoin(t *testing.T) {
	id := arel.Column[post, int64]("id")
	parent := arel.Column[post, int64]("parent_id")
	posts := arel.From[post]("blog", "posts")
	q := posts.Where(id.NotIn().And(parent.In().Or(id.NeColumn(parent)))).
		Join(arel.On(parent, posts.As("parent").Where(id.Eq(8)), id))
	sql, args, err := q.Build()
	must(t, err)
	const want = `SELECT "posts".* FROM "blog"."posts" JOIN (SELECT * FROM "blog"."posts" AS "parent" WHERE "parent"."id" = $1) AS "parent" ON "posts"."parent_id" = "parent"."id" WHERE (TRUE AND (FALSE OR "posts"."id" <> "posts"."parent_id"))`
	if sql != want || !reflect.DeepEqual(args, []any{int64(8)}) {
		t.Fatalf("%s %#v", sql, args)
	}
}

func TestInsertSource(t *testing.T) {
	id := arel.Column[post, int64]("id")
	q := arel.From[post]("public", "posts")
	m := arel.Insert[post]("public", "archive")
	for _, target := range []arel.Column[post, int64]{id, ""} {
		if sql, _, err := m.FromSelect(q, id, target).Build(); err == nil || sql != "" {
			t.Error("invalid targets", sql)
		}
	}
}
