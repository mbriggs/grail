package arel_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

func TestCreationScope(t *testing.T) {
	base := arel.From[item]("public", "items").Where(
		group.Eq(1).And(id.Gt(0).And(title.Eq("first"))),
		id.Eq(2).Or(id.Eq(3)), score.Eq(4).Not(), group.Eq(5),
		id.In(1, 2), id.EqColumn(score), title.Lower().Eq("expression"),
		attrs.IsNull(),
	).Order(id.Desc()).Limit(1)
	attrsFor := func(q arel.Select[item]) map[string]any {
		t.Helper()
		fields, err := sqlcore.ScopeForCreate(q, "public", "items")
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]any{}
		for _, a := range fields {
			if _, ok := m[a.Name()]; ok {
				t.Fatalf("duplicate %q", a.Name())
			}
			m[a.Name()] = a.Value()
		}
		if len(fields) > 0 {
			fields[0] = id.Set(99)
		}
		return m
	}
	linked := sqlcore.WhereAssociationKey(arel.From[item]("public", "items"), "parents", []string{"id"}, []arel.Argument{arel.Arg("pg_catalog", "int4", int32(8))}, []string{"team"})
	if got := attrsFor(linked); !reflect.DeepEqual(got, map[string]any{"team": int32(8)}) {
		t.Fatal(got)
	}
	branch := base.CreateWith(title.Set("explicit")).CreateWith(score.Set(9), title.Set("last"))
	expected := map[string]any{"team": int32(5), "title": "first", "attrs": nil}
	for _, q := range []arel.Select[item]{base, branch.CreateWith(), base} {
		if got := attrsFor(q); !reflect.DeepEqual(got, expected) {
			t.Fatal(got)
		}
	}
	if got := attrsFor(branch); !reflect.DeepEqual(got, map[string]any{"team": int32(5), "score": int32(9), "title": "last", "attrs": nil}) {
		t.Fatal(got)
	}
	sql, args, err := base.Build()
	must(t, err)
	sql2, args2, err := branch.Build()
	must(t, err)
	if sql != sql2 || !reflect.DeepEqual(args, args2) {
		t.Fatal(sql, args, sql2, args2)
	}
	for _, invalid := range []arel.Select[item]{
		arel.From[item]("other", "items"), arel.From[item]("public", "other"),
		arel.Function[item]("public", "items"), arel.Derived[item](base, "items"),
		base.Join(arel.JoinOn[item](base)), sqlcore.WhereAssociationKey(base, "", []string{"id"}, nil, []string{"id"}), base.Where(arel.Predicate[item]{}),
	} {
		if _, err := sqlcore.ScopeForCreate(invalid, "public", "items"); err == nil {
			t.Fatal("accepted invalid scope")
		}
	}
}

func TestCreationSlots(t *testing.T) {
	// Equal literals in distinct destination columns still have independent
	// types. A scoped SQL expression must appear in every VALUES tuple.
	scope := arel.From[item]("", "items").Where(group.Eq(7), attrs.IsNull()).
		CreateWith(score.Set(7), title.SetExpr(sqlcore.CallIn[item, string]("", "next_title")))
	fields, err := sqlcore.ScopeForCreate(scope, "", "items")
	if err != nil {
		t.Fatal(err)
	}
	stmt := arel.Insert[item]("", "items").Rows(fields, fields)
	for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		text, args, err := stmt.BuildFor(d)
		if err != nil || !reflect.DeepEqual(args, []any{int32(7), nil, int32(7)}) || strings.Count(text, `"next_title"()`) != 2 {
			t.Fatal(text, args, err)
		}
	}
}
