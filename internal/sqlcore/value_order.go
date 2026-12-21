package sqlcore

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

func invalidOrderNode(c *compiler, _ string) { c.err = errors.New("arel: invalid value order") }

func invalidOrder[T any]() []Predicate[T] {
	return []Predicate[T]{{core: predCore{write: invalidOrderNode}}}
}

type priorityGroup struct {
	params []node
	null   bool
}

// Priorities is an immutable list of ranks for one expression.
type Priorities[T, V any] struct {
	expr   Expr[T, V]
	groups []priorityGroup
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
		p.groups = append(p.groups, priorityGroup{params: []node{p.expr.param(v)}})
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
		group.params[i] = p.expr.param(v)
	}
	p.groups = append(slices.Clip(p.groups), group)
	return p
}

// KeepOthers retains unlisted rows after the listed ranks.
func (p Priorities[T, V]) KeepOthers() Priorities[T, V] { p.keep = true; return p }

func (p Priorities[T, V]) ExcludesAll() bool { return !p.keep && len(p.groups) == 0 }

func matchPriorityGroup(expr node, group priorityGroup) predCore {
	isNull := predCore{write: comparison(expr, " IS NULL", nil)}
	if group.null && len(group.params) == 0 {
		return isNull
	}
	var condition predCore
	if len(group.params) == 1 {
		condition = predCore{write: comparison(expr, " = ", group.params[0])}
	} else {
		condition = inParamsPred(expr, false, group.params)
	}
	if group.null {
		return condition.combine(" OR ", isNull)
	}
	return condition
}

func rankLiteral(rank int) node {
	text := strconv.Itoa(rank)
	return func(c *compiler, _ string) { c.writeString(text) }
}

func priorityClauses(expr node, groups []priorityGroup, keep, local bool) ([]predCore, []orderCore) {
	if len(groups) > 0 && expr == nil {
		return []predCore{{write: invalidOrderNode}}, nil
	}
	// Share parameter nodes between the membership filter and CASE.
	var filters []predCore
	if !keep {
		var all priorityGroup
		for _, group := range groups {
			all.params = append(all.params, group.params...)
			all.null = all.null || group.null
		}
		match := matchPriorityGroup(expr, all)
		match.local = local
		filters = []predCore{match}
	}
	if len(groups) == 0 {
		return filters, nil
	}
	branches := make([]node, len(groups))
	for i, group := range groups {
		branches[i] = caseWhen(matchPriorityGroup(expr, group).write, rankLiteral(i+1))
	}
	var other node
	if keep {
		other = rankLiteral(len(groups) + 1)
	}
	return filters, []orderCore{{write: caseFinishNode(branches, other), dir: " ASC"}}
}

func (p Priorities[T, V]) clauses() ([]Predicate[T], []Order[T]) {
	filters, orders := priorityClauses(p.expr.write, p.groups, p.keep, p.expr.local)
	return wrapPreds[T](filters), wrapOrders[T](orders)
}
