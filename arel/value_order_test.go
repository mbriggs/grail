package arel_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
)

func TestValueOrder(t *testing.T) {
	id := arel.Column[post, int64]("id")
	name := arel.TextColumn[post]("name")
	q := arel.From[post]("", "posts").As("p").Order(id.Desc())
	values := []string{"a", "b"}
	first := arel.Values(name, values...)
	shared := []string{"c", "d"}
	list := first.ThenGroup(shared...).ThenNull("z").Then("e")
	values[0] = "bad"
	shared[0] = "bad"
	query := q.InOrderOf(list)
	const sql = `SELECT * FROM "posts" AS "p" WHERE ("p"."name" IN ($1, $2, $3, $4, $5, $6) OR "p"."name" IS NULL) ORDER BY "p"."id" DESC, CASE WHEN "p"."name" = $1 THEN 1 WHEN "p"."name" = $2 THEN 2 WHEN "p"."name" IN ($3, $4) THEN 3 WHEN ("p"."name" = $5 OR "p"."name" IS NULL) THEN 4 WHEN "p"."name" = $6 THEN 5 END ASC`
	for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		want := sql
		if d == arel.SQLite {
			want = strings.ReplaceAll(want, "$", "?")
		}
		text, args, err := query.BuildFor(d)
		if err != nil || text != want || !reflect.DeepEqual(args, []any{"a", "b", "c", "d", "z", "e"}) {
			t.Fatal(text, args, err)
		}
	}
	text, args, err := q.InOrderOf(first.KeepOthers()).Build()
	if err != nil || strings.Contains(text, "WHERE") || !strings.HasSuffix(text, "ELSE 3 END ASC") || !reflect.DeepEqual(args, []any{"a", "b"}) {
		t.Fatal(text, args, err)
	}
	empty := arel.Values(name).ThenGroup()
	text, _, err = q.InOrderOf(empty).Build()
	if err != nil || !strings.Contains(text, " WHERE FALSE ") || strings.Contains(text, "CASE") {
		t.Fatal(text, err)
	}
	original, _, err := q.Build()
	must(t, err)
	text, _, err = q.InOrderOf(empty.KeepOthers()).Build()
	if err != nil || text != original {
		t.Fatal(text, err)
	}
	for _, bad := range []arel.ValueOrder[post]{nil, arel.Priorities[post, string]{}.Then("x")} {
		if _, _, err := q.InOrderOf(bad).Build(); err == nil {
			t.Fatal("invalid value order")
		}
	}
}

func TestPostgresValueOrder(t *testing.T) {
	db, _, q := fixture(t)
	right := q.As("details").Where(score.Gt(2))
	joined := q.Join(arel.On(id, right, id).Left())
	label := arel.Ref[item]("details", title)
	ids(t, db, joined.InOrderOf(arel.Values(label, "red skies").ThenNull()), 2, 3)
	source := q.Project(id, score.As("points"))
	cte := arel.From[item]("", "ranked").With(arel.Named("ranked", source))
	points := arel.Column[item, int32]("points")
	ids(t, db, cte.InOrderOf(arel.Values(points, 2, 7)), 3, 2)
	// An array is one field value. ThenGroup is the explicit grouping API.
	ids(t, db, q.InOrderOf(arel.Values(flags, []string{"y"}, []string{"x", "y"})), 2, 1)
}
