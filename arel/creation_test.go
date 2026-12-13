package arel_test

import (
	"reflect"
	"testing"

	"grail/arel"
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
		fields, err := q.ScopeForCreate("public", "items")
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
	sql, args := base.SQL()
	sql2, args2 := branch.SQL()
	if sql != sql2 || !reflect.DeepEqual(args, args2) {
		t.Fatal(sql, args, sql2, args2)
	}
	for _, invalid := range []arel.Select[item]{
		arel.From[item]("other", "items"), arel.From[item]("public", "other"),
		arel.Function[item]("public", "items"), arel.Derived[item](base, "items"),
		base.Join(arel.Cross[item](base)), base.WhereKey([]string{"id"}, nil), base.Where(arel.Predicate[item]{}),
	} {
		if _, err := invalid.ScopeForCreate("public", "items"); err == nil {
			t.Fatal("accepted invalid scope")
		}
	}
}
