package arel_test

import (
	"reflect"
	"testing"

	"github.com/mbriggs/grail/arel"
)

func TestProjectionBuild(t *testing.T) {
	id := arel.Column[post, int64]("id")
	title := arel.TextColumn[post]("title")
	src := arel.From[post]("", "posts").Project(id).Where(id.Eq(4)).Order(id.Desc()).Offset(2)
	p := title.SelectFrom(src.Limit(9).ForUpdate())
	text, args, err := p.BuildFirstFor(arel.PostgreSQL)
	if err != nil || text != `SELECT "posts"."title" FROM "posts" WHERE "posts"."id" = $1 ORDER BY "posts"."id" DESC LIMIT $2 OFFSET $3 FOR UPDATE` || !reflect.DeepEqual(args, []any{int64(4), 1, 2}) {
		t.Fatal(text, args, err)
	}
	if _, allArgs, buildErr := p.Build(); buildErr != nil || !reflect.DeepEqual(allArgs, []any{int64(4), 9, 2}) {
		t.Fatal(allArgs, buildErr)
	}
	if _, _, buildFirstForErr := p.BuildFirstFor(arel.SQLite); buildFirstForErr == nil {
		t.Fatal("SQLite accepted a row lock")
	}
	type summary struct {
		Title *string
		ID    int64
	}
	outputs := []arel.Output[post, summary]{arel.IntoNull(title, func(s *summary) **string { return &s.Title })}
	rows := arel.SelectInto(src, arel.Into(id, func(s *summary) *int64 { return &s.ID }), outputs...)
	outputs[0] = arel.Output[post, summary]{}
	text, args, err = rows.BuildFirstFor(arel.SQLite)
	if err != nil || text != `SELECT "posts"."id", "posts"."title" FROM "posts" WHERE "posts"."id" = ?1 ORDER BY "posts"."id" DESC LIMIT ?2 OFFSET ?3` || !reflect.DeepEqual(args, []any{int64(4), 1, 2}) {
		t.Fatal(text, args, err)
	}
	var s summary
	dest := rows.Destinations(&s)
	if len(dest) != 2 || dest[0] != &s.ID || dest[1] != &s.Title {
		t.Fatal(dest)
	}
	if _, _, err := arel.SelectInto(src, outputs[0]).Build(); err == nil {
		t.Fatal("accepted missing output")
	}
	if _, _, err := src.Where(id.InQuery(arel.Projection[int64]{})).Build(); err == nil {
		t.Fatal("accepted missing scalar")
	}
}
