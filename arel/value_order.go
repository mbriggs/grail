package arel

import (
	"slices"

	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// ValueOrder ties an ordering to its row type after Values checks the field type.
type ValueOrder[T any] interface {
	// ExcludesAll reports an empty priority list with filtering enabled.
	ExcludesAll() bool
	clauses() ([]Predicate[T], []Order[T])
}

// InOrderOf appends priorities after existing orders. By default only
// rows matching a priority are included.
func (q Select[T]) InOrderOf(order ValueOrder[T]) Select[T] {
	if order != nil && order.ExcludesAll() {
		return q.None()
	}
	filters, orders := valueOrderClauses(order)
	return q.Where(filters...).Order(orders...)
}

// valueOrderClauses separates predicates from sort keys so a through
// association can filter its middle table and sort the outer query.
func valueOrderClauses[T any](order ValueOrder[T]) ([]Predicate[T], []Order[T]) {
	if order == nil {
		return invalidOrder[T](), nil
	}
	return order.clauses()
}

func invalidOrder[T any]() []Predicate[T] {
	return []Predicate[T]{ast.Wrap[Predicate[T]](ast.PredCore{Write: ast.InvalidOrderNode})}
}

// Priorities is an immutable list of ranks for one expression.
type Priorities[T, V any] struct {
	expr   Expr[T, V]
	groups []ast.PriorityGroup
	keep   bool
}

// Values starts a priority list with one rank per value, highest first.
func Values[T, V any](field Value[T, V], values ...V) Priorities[T, V] {
	return Priorities[T, V]{expr: requiredExpr(field)}.Then(values...)
}

// Then gives each additional value its own rank.
func (p Priorities[T, V]) Then(values ...V) Priorities[T, V] {
	p.groups = slices.Clip(p.groups)
	for _, v := range values {
		p.groups = append(p.groups, ast.PriorityGroup{Params: []ast.Node{p.expr.param(v)}})
	}
	return p
}

// ThenGroup gives all supplied values the same rank.
func (p Priorities[T, V]) ThenGroup(values ...V) Priorities[T, V] {
	if len(values) == 0 {
		return p
	}
	return p.addGroup(false, values)
}

// ThenNull ranks SQL NULL together with any supplied values.
func (p Priorities[T, V]) ThenNull(values ...V) Priorities[T, V] {
	return p.addGroup(true, values)
}

func (p Priorities[T, V]) addGroup(null bool, values []V) Priorities[T, V] {
	group := ast.PriorityGroup{Null: null, Params: make([]ast.Node, len(values))}
	for i, v := range values {
		group.Params[i] = p.expr.param(v)
	}
	p.groups = append(slices.Clip(p.groups), group)
	return p
}

// KeepOthers retains unlisted rows after the listed ranks.
func (p Priorities[T, V]) KeepOthers() Priorities[T, V] { p.keep = true; return p }
func (p Priorities[T, V]) ExcludesAll() bool            { return !p.keep && len(p.groups) == 0 }

func (p Priorities[T, V]) clauses() ([]Predicate[T], []Order[T]) {
	filters, orders := ast.PriorityClauses(ast.Read(p.expr).Write, p.groups, p.keep, ast.Read(p.expr).Local)
	return ast.WrapAll[Predicate[T]](filters), ast.WrapAll[Order[T]](orders)
}
