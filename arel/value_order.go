package arel

import (
	"errors"
	"slices"
	"strconv"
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
	filters, orders := ValueOrderClauses(order)
	return q.Where(filters...).Order(orders...)
}

// ValueOrderClauses separates predicates from sort keys so a through
// association can filter its middle table and sort the outer query.
func ValueOrderClauses[T any](order ValueOrder[T]) ([]Predicate[T], []Order[T]) {
	if order == nil {
		return invalidOrder[T](), nil
	}
	return order.clauses()
}

func invalidOrder[T any]() []Predicate[T] {
	return []Predicate[T]{{write: func(c *compiler, _ string) { c.err = errors.New("arel: invalid value order") }}}
}

type priorityGroup struct {
	params []node
	null   bool
}

// Priorities is an immutable list of ranks for one expression.
type Priorities[T, V any] struct {
	expr    Expr[T, V]
	literal func(V) node
	groups  []priorityGroup
	keep    bool
}

// Values starts a priority list with one rank per value, highest first.
func Values[T, V any](field Value[T, V], values ...V) Priorities[T, V] {
	p := Priorities[T, V]{expr: field.Expr()}
	if f, ok := field.(interface{ literal(V) node }); ok {
		p.literal = f.literal
	}
	return p.Then(values...)
}

func (p Priorities[T, V]) param(v V) node {
	if p.literal != nil {
		return p.literal(v)
	}
	return value(v)
}

// Then gives each additional value its own rank.
func (p Priorities[T, V]) Then(values ...V) Priorities[T, V] {
	p.groups = slices.Clip(p.groups)
	for _, v := range values {
		p.groups = append(p.groups, priorityGroup{params: []node{p.param(v)}})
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
	group := priorityGroup{null: null, params: make([]node, len(values))}
	for i, v := range values {
		group.params[i] = p.param(v)
	}
	p.groups = append(slices.Clip(p.groups), group)
	return p
}

// KeepOthers retains unlisted rows after the listed ranks.
func (p Priorities[T, V]) KeepOthers() Priorities[T, V] { p.keep = true; return p }

func (p Priorities[T, V]) ExcludesAll() bool { return !p.keep && len(p.groups) == 0 }

func (p Priorities[T, V]) match(group priorityGroup) Predicate[T] {
	if group.null && len(group.params) == 0 {
		return p.expr.IsNull()
	}
	var condition Predicate[T]
	if len(group.params) == 1 {
		condition = p.expr.compare(" = ", group.params[0])
	} else {
		condition = p.expr.inParams(false, group.params)
	}
	if group.null {
		return condition.Or(p.expr.IsNull())
	}
	return condition
}

func rankLiteral(rank int) node {
	text := strconv.Itoa(rank)
	return func(c *compiler, _ string) { c.WriteString(text) }
}

func (p Priorities[T, V]) clauses() ([]Predicate[T], []Order[T]) {
	if len(p.groups) > 0 && p.expr.write == nil {
		return invalidOrder[T](), nil
	}
	// Share parameter nodes between the membership filter and CASE.
	var filters []Predicate[T]
	if !p.keep {
		var all priorityGroup
		for _, group := range p.groups {
			all.params = append(all.params, group.params...)
			all.null = all.null || group.null
		}
		filters = []Predicate[T]{p.match(all)}
	}
	if len(p.groups) == 0 {
		return filters, nil
	}
	ranks := Cases[T, int]{branches: make([]node, len(p.groups))}
	for i, group := range p.groups {
		ranks.branches[i] = caseWhen(p.match(group).write, rankLiteral(i+1))
	}
	var other node
	if p.keep {
		other = rankLiteral(len(p.groups) + 1)
	}
	return filters, []Order[T]{ranks.finish(other).Asc()}
}
