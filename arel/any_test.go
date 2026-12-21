package arel_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestEqAny(t *testing.T) {
	db, _, q := fixture(t)
	q = q.As("chosen")
	// Reverse the operands when the column itself holds an array.
	ids(t, db, q.Where(flags.Contains("x")), 1)
	input := []int32{1, 3, 1}
	pred := arel.EqAny(id, input)
	input[0], input[2] = 2, 2
	ids(t, db, q.Where(pred), 1, 3)
	ids(t, db, q.Where(pred.Not()), 2)
	for _, values := range [][]int32{nil, {}} {
		p := arel.EqAny(id, values)
		ids(t, db, q.Where(p))
		ids(t, db, q.Where(p.Not()), 1, 2, 3)
	}
	ids(t, db, q.Where(arel.EqAny(title, []string{"Blue skies", "' OR TRUE --"})), 1)
	sql, args, err := q.Where(pred.Or(pred)).Build()
	if err != nil || len(args) != 1 || strings.Count(sql, `"chosen"."id" = ANY ($1)`) != 2 {
		t.Fatal(sql, args, err)
	}
	if sql, _, err = q.Where(pred).BuildFor(arel.SQLite); err == nil || sql != "" {
		t.Fatal(sql, err)
	}
	if sql, _, err = q.Where(arel.EqAny[item, int32](nil, nil).Not()).Build(); err == nil || sql != "" {
		t.Fatal(sql, err)
	}
	// SQL UNKNOWN survives negation when a nonmatching list includes NULL.
	one := int32(1)
	nullable := arel.Column[item, *int32]("id")
	p := arel.EqAny(nullable, []*int32{&one, nil})
	ids(t, db, q.Where(p), 1)
	ids(t, db, q.Where(p.Not()))
}

func TestArrayBindLimit(t *testing.T) {
	db, _, q := fixture(t)
	values := make([]int32, 1<<16)
	for i := range values {
		values[i] = int32(i + 2)
	}
	expanded := q.Where(id.In(values...))
	_, args, err := expanded.Build()
	must(t, err)
	if len(args) != len(values) {
		t.Fatal(len(args))
	}
	_, err = record.Pluck(t.Context(), pgdb.Wrap(db), id.SelectFrom(expanded))
	if err == nil || !strings.Contains(err.Error(), "65535") {
		t.Fatalf("expected bind limit, got %v", err)
	}
	bound := q.Where(arel.EqAny(id, values))
	_, args, err = bound.Build()
	must(t, err)
	if len(args) != 1 || !slices.Equal(args[0].([]int32), values) {
		t.Fatal("expected one intact array")
	}
	ids(t, db, bound, 2, 3)
}

// Include predicate construction and SQL compilation. The driver and the
// database do separate work to encode and execute the bound parameters.
func BenchmarkMembershipBinds(b *testing.B) {
	q := arel.From[item]("", "items")
	values := make([]int32, 4096)
	for i := range values {
		values[i] = int32(i + 1)
	}
	for _, tc := range []struct {
		build func() arel.Predicate[item]
		name  string
		binds int
	}{
		{name: "expanded", build: func() arel.Predicate[item] { return id.In(values...) }, binds: len(values)},
		{name: "array", build: func() arel.Predicate[item] { return arel.EqAny(id, values) }, binds: 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				text, args, err := q.Where(tc.build()).Build()
				if err != nil || len(args) != tc.binds || text == "" {
					b.Fatal(len(args), err)
				}
			}
		})
	}
}
