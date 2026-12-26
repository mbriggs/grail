package arel_test

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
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
	update := arel.Update[post]("", "posts").Where(ok)
	insert := arel.Insert[post]("", "posts")
	var absent arel.Scope[post]
	for name, build := range map[string]func() statement{
		"zero fallback":     func() statement { return update.Set(sqlcore.ColumnSetWhen("id", id.Eq(8), e)) },
		"nil fallback":      func() statement { return update.Set(sqlcore.ColumnSetWhen("id", id.Eq(8), nil)) },
		"conflict target":   func() statement { return insert.Values(id.Set(7)).OnConflict(nil) },
		"delete column":     func() statement { return arel.Delete[post]("", "posts").Where(id.EqColumn(nil)) },
		"derived":           func() statement { return arel.Derived(absent, "x") },
		"exists":            func() statement { return update.Set(id.Set(3)).Where(arel.Exists[post](absent).Not()) },
		"join":              func() statement { return base.Join(arel.JoinOn[post](absent)) },
		"left field":        func() statement { return base.Join(arel.On[post](nil, base.As("x"), id)) },
		"right field":       func() statement { return base.Join(arel.On(id, base.As("x"), nil)) },
		"priority":          func() statement { return base.InOrderOf(arel.Values[post, int](nil, 1)) },
		"projection source": func() statement { return id.SelectFrom(absent) },
		"count source":      func() statement { return arel.CountOf(absent, id) },
		"count field":       func() statement { return arel.CountOf[post, int](base, nil) },
		"minimum":           func() statement { return arel.Minimum[post, int](base, nil) },
		"maximum":           func() statement { return arel.Maximum[post, int](base, nil) },
		"project nil":       func() statement { return base.Project(id, nil) },
		"project zero":      func() statement { return base.Project(e) },
		"alias":             func() statement { return base.Project(e.As("x")) },
		"group":             func() statement { return base.GroupBy(id, e) },
		"call":              func() statement { return base.Project(sqlcore.CallIn[post, int]("", "abs", nil)) },
		"and":               func() statement { return base.Where(ok.And(p)) },
		"or":                func() statement { return base.Where(p.Or(ok)) },
		"not":               func() statement { return base.Where(p.Not()) },
		"order":             func() statement { return base.Order(order) },
		"cross condition":   func() statement { return base.Join(arel.JoinOn[post](base.As("other")).And(p)) },
		"joined order":      func() statement { return base.Order(sqlcore.OrderFrom[post]("other", order)) },
		"count distinct":    func() statement { return base.Project(e.CountDistinct()) },
		"comparison":        func() statement { return base.Where(e.Eq(1)) },
		"missing rhs":       func() statement { return base.Where(id.Expr().EqExpr(e)) },
		"nil rhs":           func() statement { return base.Where(id.Expr().NeExpr(nil)) },
		"arithmetic":        func() statement { return base.Project(id.Expr().AddExpr(e)) },
		"coalesce":          func() statement { return base.Project(id.Coalesce(e)) },
		"delete":            func() statement { return arel.Delete[post]("", "posts").Where(ok.Or(p)) },
		"nested exclusion":  func() statement { return arel.Delete[post]("", "posts").Where(id.Expr().AddExpr(e).NotIn()) },
		"empty exclusion":   func() statement { return arel.Delete[post]("", "posts").Where(e.NotIn()) },
		"returning":         func() statement { return arel.Update[post]("", "posts").Set(id.Set(1)).Where(ok).Returning(nil) },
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
	// On SQLite the words TRUE and FALSE can name columns.
	for dialect, want := range map[arel.Dialect]string{arel.PostgreSQL: "WHERE FALSE AND TRUE AND", arel.SQLite: "WHERE 1 = 0 AND 1 = 1 AND"} {
		q := arel.From[post]("", "posts").Where(id.Expr().Add(2).In(), id.Expr().Add(3).NotIn(), id.Eq(7))
		sql, args, err := q.BuildFor(dialect)
		if err != nil || len(args) != 1 || args[0] != 7 || !strings.Contains(sql, want) {
			t.Errorf("%v: %s %v %v", dialect, sql, args, err)
		}
	}
}

// A missing second condition can leave a valid statement with only the
// first filter in the compiler buffer. Never expose that wider query.
func TestInspectionRejectsPartialSQL(t *testing.T) {
	id := arel.Column[post, int]("id")
	q := arel.From[post]("", "posts").Where(id.Eq(7), arel.Predicate[post]{})
	for name, inspect := range map[string]func() (string, []any, error){
		"select": q.Build, "first": sqlcore.FirstQuery(q).Build, "count": q.BuildCount,
		"exists": q.BuildExists, "projection": id.SelectFrom(q).Build,
	} {
		if sql, args, err := inspect(); err == nil || sql != "" || args != nil {
			t.Errorf("%s returned %q with %v, error %v", name, sql, args, err)
		}
	}
}

func TestInvalidCast(t *testing.T) {
	q := arel.From[item]("", "items")
	for _, name := range []string{"", "int4\x00rest"} {
		arg := arel.Arg("pg_catalog", name, int32(1))
		r := span
		r.Subtype = name
		for path, build := range map[string]func() (string, []any, error){
			"range": q.Where(r.Contains(2)).Build,
			"key":   sqlcore.WhereAssociationKey(q, "", []string{"id"}, []arel.Argument{arg}, []string{"id"}).Build,
			"batch": func() (string, []any, error) {
				return sqlcore.MatchKeysFor(q, arel.PostgreSQL, "", []string{"id"}, [][]arel.Argument{{arg}})
			},
			"column": arel.Delete[item]("", "items").Where(arel.Column[item, int32](name).NotIn()).Build,
		} {
			if sql, args, err := build(); err == nil || sql != "" || args != nil {
				t.Errorf("%s: invalid type %q compiled as %q %v: %v", path, name, sql, args, err)
			}
		}
	}
}
