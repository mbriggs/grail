package arel_test

import (
	"strings"
	"testing"

	"grail/arel"
)

// A missing operand must never disappear, become SQL NULL, or let an
// incomplete write reach the driver. Exercise construction inside each test.
func TestMissingOperands(t *testing.T) {
	type statement interface {
		BuildFor(arel.Dialect) (string, []any, error)
	}
	id := arel.Column[post, int]("id")
	ok := id.Eq(7)
	base := arel.From[post]("", "posts").Where(ok)
	var p arel.Predicate[post]
	var e arel.Expr[post, int]
	var order arel.Order[post]
	for name, build := range map[string]func() statement{
		"project nil":      func() statement { return base.Project(id, nil) },
		"project zero":     func() statement { return base.Project(e) },
		"alias":            func() statement { return base.Project(e.As("x")) },
		"group":            func() statement { return base.GroupBy(id, e) },
		"call":             func() statement { return base.Project(arel.Call[post, int]("abs", nil)) },
		"and":              func() statement { return base.Where(ok.And(p)) },
		"or":               func() statement { return base.Where(p.Or(ok)) },
		"not":              func() statement { return base.Where(p.Not()) },
		"order":            func() statement { return base.Order(order) },
		"cross condition":  func() statement { return base.Join(arel.Cross[post](base.As("other")).And(p)) },
		"joined order":     func() statement { return base.Order(arel.OrderFrom[post]("other", order)) },
		"count distinct":   func() statement { return base.Project(e.CountDistinct()) },
		"filter":           func() statement { return base.Project(id.Count().Filter(p)) },
		"window":           func() statement { return base.Project(e.Over(arel.Window[post]{})) },
		"comparison":       func() statement { return base.Where(e.Eq(1)) },
		"missing rhs":      func() statement { return base.Where(id.Expr().EqExpr(e)) },
		"nil rhs":          func() statement { return base.Where(id.Expr().NeExpr(nil)) },
		"arithmetic":       func() statement { return base.Project(id.Expr().AddExpr(e)) },
		"coalesce":         func() statement { return base.Project(id.Coalesce(e)) },
		"case condition":   func() statement { return base.Project(arel.Case(p, 1).End()) },
		"empty case":       func() statement { return base.Project(arel.Cases[post, int]{}.End()) },
		"only else":        func() statement { return base.Project(arel.Cases[post, int]{}.Else(2)) },
		"case result":      func() statement { return base.Project(arel.Cases[post, int]{}.WhenExpr(ok, e).End()) },
		"case else":        func() statement { return base.Project(arel.Case(ok, 1).ElseExpr(e)) },
		"delete":           func() statement { return arel.Delete[post]("", "posts").Where(ok.Or(p)) },
		"nested exclusion": func() statement { return arel.Delete[post]("", "posts").Where(id.Expr().AddExpr(e).NotIn()) },
		"empty exclusion":  func() statement { return arel.Delete[post]("", "posts").Where(e.NotIn()) },
		"returning":        func() statement { return arel.Update[post]("", "posts").Set(id.Set(1)).Where(ok).Returning(nil) },
	} {
		t.Run(name, func(t *testing.T) {
			q := build()
			for _, dialect := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
				sql, args, err := q.BuildFor(dialect)
				if err == nil || sql != "" || args != nil {
					t.Errorf("dialect %v: %q, %v, %v", dialect, sql, args, err)
				}
			}
		})
	}
}

func TestEmptyMembershipDiscardsBinds(t *testing.T) {
	id := arel.Column[post, int]("id")
	for _, dialect := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		q := arel.From[post]("", "posts").Where(id.Expr().Add(2).In(), id.Expr().Add(3).NotIn(), id.Eq(7))
		sql, args, err := q.BuildFor(dialect)
		if err != nil || len(args) != 1 || args[0] != 7 || !strings.Contains(sql, "WHERE FALSE AND TRUE AND") {
			t.Errorf("%v: %s %v %v", dialect, sql, args, err)
		}
	}
}

// A missing second condition can leave a valid statement with only the
// first filter in the compiler buffer. Never expose that wider query.
func TestInspectionRejectsPartialSQL(t *testing.T) {
	id := arel.Column[post, int]("id")
	q := arel.From[post]("", "posts").Where(id.Eq(7), arel.Predicate[post]{})
	if sql, args, err := q.Build(); err == nil || sql != "" || args != nil {
		t.Fatal(sql, args, err)
	}
	for name, inspect := range map[string]func() (string, []any){
		"select": q.SQL, "first": q.FirstSQL, "count": q.CountSQL,
		"exists": q.ExistsSQL, "projection": id.SelectFrom(q).SQL,
	} {
		if sql, args := inspect(); sql != "" || args != nil {
			t.Errorf("%s returned %q with %v", name, sql, args)
		}
	}
}
