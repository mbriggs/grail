package arel_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
)

func TestBoundFields(t *testing.T) {
	id := arel.BindOrdered[*post, int64]("author_id")
	owner := arel.BindField[*author, int64]("id")
	title := arel.BindText[*post]("title")
	posts := arel.From[*post]("data", "posts").As("p")
	users := arel.From[*author]("data", "authors").As("a")
	values := []int64{1, 2}
	q := arel.Query(posts.Where(
		id.InQuery(owner.SelectFrom(users.Where(owner.In(values...).Or(owner.Eq(5))))),
		title.Like("a%").Or(title.ILike("b%")),
		id.Lt(4).And(id.Lte(4)).And(id.Gt(0)).And(id.Gte(1)),
		id.Between(1, 3).And(id.Ne(2)).And(id.NotIn(7)),
		title.IsNull().Or(title.IsNotNull()),
	).Order(id.Asc(), title.Desc()))
	values[0] = 6
	sql, args, err := q.Build()
	must(t, err)
	uid := arel.Column[*author, int64]("id")
	userID := arel.Ordered[*post, int64]{Column: "author_id"}
	name := arel.TextColumn[*post]("title")
	wantSQL, wantArgs, err := posts.Where(
		userID.InQuery(uid.SelectFrom(users.Where(uid.In(1, 2).Or(uid.Eq(5))))),
		name.Like("a%").Or(name.ILike("b%")),
		userID.Lt(4).And(userID.Lte(4)).And(userID.Gt(0)).And(userID.Gte(1)),
		userID.Between(1, 3).And(userID.Ne(2)).And(userID.NotIn(7)),
		name.IsNull().Or(name.IsNotNull()),
	).Order(userID.Asc(), name.Desc()).Build()
	must(t, err)
	if sql != wantSQL || !reflect.DeepEqual(args, wantArgs) {
		t.Fatalf("got %s %v, want %s %v", sql, args, wantSQL, wantArgs)
	}
	if id.FieldName(nil) != "author_id" || arel.Name(id) != "author_id" || arel.ColumnOf(id) != userID.Column ||
		id.SetPtr(nil).Value() != nil || id.SetPtr(&values[0]).Value() != int64(6) || title.Null().Name() != "title" {
		t.Fatal("field lost name or assignment")
	}
	if _, _, err := arel.Query[*post](nil).Build(); err == nil {
		t.Fatal("missing scope compiled")
	}
	if _, _, err := id.SelectFrom(nil).BuildFor(arel.PostgreSQL); err == nil {
		t.Fatal("missing projection source compiled")
	}
}

func TestBoundSQLiteFields(t *testing.T) {
	day := arel.BindSQLiteDate[*post]("day")
	text := arel.BindSQLiteText[*post]("name")
	at := time.Date(2026, 1, 1, 23, 0, 0, 0, time.FixedZone("local", -6*3600))
	q := arel.From[*post]("", "posts").Where(day.Eq(at), text.Glob("a*"))
	sql, args, err := day.SelectFrom(q).BuildFor(arel.SQLite)
	must(t, err)
	if sql != `SELECT "posts"."day" FROM "posts" WHERE "posts"."day" = ?1 AND "posts"."name" GLOB ?2` ||
		!reflect.DeepEqual(args, []any{"2026-01-01", "a*"}) || day.Set(at).Value() != "2026-01-01" {
		t.Fatalf("%s %v", sql, args)
	}
}

func TestBoundNumber(t *testing.T) {
	series := arel.From[*post]("", "posts")
	count := arel.BindNumber[*post, int32, int64, float64]("stars")
	n := arel.NumberOf(count)
	var total arel.Projection[int64]
	var mean arel.Projection[*float64]
	total, mean = arel.Sum(series, n), arel.Average(series, n)
	want := arel.NumericColumn[*post, int32, int64, float64]("stars")
	if n != want || arel.NumberOf(want) != want {
		t.Fatal(n, want)
	}
	if _, _, err := total.BuildFor(arel.PostgreSQL); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mean.BuildFor(arel.PostgreSQL); err != nil {
		t.Fatal(err)
	}
}
