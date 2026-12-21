package arel

import (
	"slices"
	"strconv"
)

type joinCore struct {
	kind       string
	alias      string
	source     node
	conditions []predCore
	lateral    bool
	parent     bool
}

func (q selectCore) joinsAlias(d Dialect, name string) bool {
	for _, j := range q.joins {
		if d.sameAlias(name, j.alias) {
			return true
		}
	}
	return false
}

// Keep generated names local to the SELECT. A derived table exposes its
// alias here, while its internal joins belong to a separate scope.
func (q selectCore) freeAlias(d Dialect, base, reserved string) string {
	name := base
	// Only the table, the reserved name and each existing join can collide.
	for n := 1; n <= len(q.joins)+2; n++ {
		if !d.sameAlias(name, q.qualifier()) && !d.sameAlias(name, reserved) && !q.joinsAlias(d, name) {
			break
		}
		name = base + "_"
		if n > 1 {
			name += strconv.Itoa(n)
		}
	}
	return name
}

func (j joinCore) write(c *compiler, s string) {
	// PostgreSQL requires an inner join for ON. SQLite accepts ON with
	// CROSS JOIN and uses the explicit CROSS to constrain join order.
	if j.kind == " CROSS JOIN " && len(j.conditions) > 0 && c.dialect == PostgreSQL {
		j.kind = " JOIN "
	}
	c.writeString(j.kind)
	if j.lateral {
		c.postgresOnly("LATERAL")
		c.writeString("LATERAL ")
	}
	j.source.render(c, j.alias)
	if j.kind == " CROSS JOIN " && len(j.conditions) == 0 {
		return
	}
	if len(j.conditions) == 0 {
		c.writeString(" ON TRUE")
		return
	}
	conditions(c, s, " ON ", j.conditions)
}

// Join defaults to an inner join. Right-side queries keep their filters and limits.
type Join[T any] struct{ core joinCore }

func (j Join[T]) Left() Join[T]    { j.core.kind = " LEFT JOIN "; return j }
func (j Join[T]) Right() Join[T]   { j.core.kind = " RIGHT JOIN "; return j }
func (j Join[T]) Full() Join[T]    { j.core.kind = " FULL JOIN "; return j }
func (j Join[T]) Lateral() Join[T] { j.core.lateral = true; return j }
func (j Join[T]) And(ps ...Predicate[T]) Join[T] {
	j.core.conditions = append(slices.Clip(j.core.conditions), unwrapPreds(ps)...)
	return j
}

// JoinOn accepts arbitrary predicates scoped to the left source. Use Ref to
// address projected columns on the right. Empty conditions mean ON TRUE.
func JoinOn[L, R any](right Scope[R], ps ...Predicate[L]) Join[L] {
	q := Query(right)
	return JoinOnAs(q, q.core.qualifier(), ps...)
}

// SQLite recursive references must be directly in FROM or JOIN.
// Only a bare source can lose its SELECT without changing the result.
//
//go:noinline
func (q selectCore) bareTable() bool {
	return q.derived == nil && !q.from.function && !q.distinct && q.lock == "" && q.wait == "" &&
		q.limit == nil && q.offset == nil && len(q.ctes)+len(q.filters)+len(q.projects)+len(q.group)+len(q.having)+len(q.order)+len(q.joins)+len(q.distinctOn) == 0
}

//go:noinline
func joinOnCore(q selectCore, alias string, ps []predCore) joinCore {
	return joinCore{kind: " JOIN ", conditions: ps, alias: alias, source: func(c *compiler, alias string) {
		if c.dialect == SQLite && q.bareTable() {
			q.from.appendSQL(c)
			c.writeString(" AS ")
			c.ident(alias)
			return
		}
		c.writeByte('(')
		q.appendSQL(c)
		c.writeString(") AS ")
		c.ident(alias)
	}}
}

// JoinOnAs names the derived table independently of its internal aliases.
func JoinOnAs[L, R any](q Select[R], alias string, ps ...Predicate[L]) Join[L] {
	return Join[L]{core: joinOnCore(q.core, alias, unwrapPreds(ps))}
}

func Cross[L, R any](right Scope[R]) Join[L] {
	j := JoinOn[L](right)
	j.core.kind = " CROSS JOIN "
	return j
}

func On[L, R, V any](left Field[L, V], right Scope[R], key Field[R, V]) Join[L] {
	q := Query(right)
	return JoinOn(q, Expr[L, V]{write: field(left)}.EqExpr(Ref[L](q.core.qualifier(), key)))
}

//go:noinline
func orderFromCore(alias string, o orderCore) orderCore {
	return orderCore{write: func(c *compiler, _ string) { o.write.render(c, alias) }, dir: o.dir, nulls: o.nulls}
}

// OrderFrom qualifies an ordering against a joined source in another row scope.
func OrderFrom[T, R any](alias string, o Order[R]) Order[T] {
	return Order[T]{core: orderFromCore(alias, o.core)}
}

// AllColumns projects the current source alongside other terms in a join.
func AllColumns[T any]() Term[T] { return rawTerm[T]{(*compiler).allColumns} }
