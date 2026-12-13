package arel

import "slices"

// Join defaults to an inner join. Right-side queries keep their filters and limits.
type Join[T any] struct {
	kind       string
	source     func(*compiler)
	conditions []Predicate[T]
	lateral    bool
	parent     bool
}

func (j Join[T]) write(c *compiler, s string) {
	if j.lateral {
		c.postgresOnly("LATERAL")
		c.WriteString("LATERAL ")
	}
	j.source(c)
	if j.kind == " CROSS JOIN " {
		return
	}
	if len(j.conditions) == 0 {
		c.WriteString(" ON TRUE")
		return
	}
	conditions(c, s, " ON ", j.conditions)
}

func (j Join[T]) Left() Join[T]    { j.kind = " LEFT JOIN "; return j }
func (j Join[T]) Right() Join[T]   { j.kind = " RIGHT JOIN "; return j }
func (j Join[T]) Full() Join[T]    { j.kind = " FULL JOIN "; return j }
func (j Join[T]) Lateral() Join[T] { j.lateral = true; return j }
func (j Join[T]) And(ps ...Predicate[T]) Join[T] {
	j.conditions = append(slices.Clip(j.conditions), ps...)
	return j
}

// JoinOn accepts arbitrary predicates scoped to the left source. Use Ref to
// address projected columns on the right. Empty conditions mean ON TRUE.
func JoinOn[L, R any](right Source[R], ps ...Predicate[L]) Join[L] {
	q := right.Query()
	return JoinOnAs(q, q.qualifier(), ps...)
}

// SQLite recursive references must be directly in FROM or JOIN.
// Only a bare source can lose its SELECT without changing the result.
func (q Select[T]) bareTable() bool {
	return q.derived == nil && !q.from.function && !q.distinct && q.lock == "" && q.wait == "" &&
		q.limit == nil && q.offset == nil && len(q.ctes)+len(q.filters)+len(q.projects)+len(q.group)+len(q.having)+len(q.order)+len(q.joins)+len(q.distinctOn) == 0
}

// JoinOnAs names the derived table independently of its internal aliases.
func JoinOnAs[L, R any](q Select[R], alias string, ps ...Predicate[L]) Join[L] {
	return Join[L]{kind: " JOIN ", conditions: slices.Clone(ps), source: func(c *compiler) {
		if c.dialect == SQLite && q.bareTable() {
			q.from.appendSQL(c)
			c.WriteString(" AS ")
			c.ident(alias)
			return
		}
		c.WriteByte('(')
		q.appendSQL(c)
		c.WriteString(") AS ")
		c.ident(alias)
	}}
}

func Cross[L, R any](right Source[R]) Join[L] {
	j := JoinOn[L](right)
	j.kind = " CROSS JOIN "
	return j
}

func On[L, R, V any](left Field[L, V], right Source[R], key Field[R, V]) Join[L] {
	q := right.Query()
	return JoinOn(q, left.column().Expr().EqExpr(Ref[L](q.qualifier(), key)))
}

// OrderFrom qualifies an ordering against a joined source in another row scope.
func OrderFrom[T, R any](alias string, o Order[R]) Order[T] {
	return Order[T]{write: func(c *compiler, _ string) { o.write.render(c, alias) }, dir: o.dir, nulls: o.nulls}
}

// AllColumns projects the current source alongside other terms in a join.
func AllColumns[T any]() Term[T] {
	return Expr[T, any]{write: func(c *compiler, s string) { c.ident(s); c.WriteString(".*") }}
}
