package arel

import "errors"

// Column is relative to the current source. Its qualifier is resolved when
// compiling, so a table, alias and function can share the same column set.
type Column[T, V any] string

// Field accepts columns and specialized columns with the same row and value types.
type Field[T, V any] interface {
	Target[T]
	FieldType(V)
	literalEncoder() func(V) node
}

func (Column[T, V]) literalEncoder() func(V) node { return nil }

type assignCore struct {
	value      any
	expression node
	name       string
}

type predCore struct {
	write node
	// Creation uses only conjunctive literal equalities.
	eachEquality func(func(assignCore)) bool
	partial      node
	// A grouped write can recheck comparisons on the target row after a
	// lock wait. A mixed AND can still contribute some of its conjuncts.
	local bool
}

//go:noinline
func (p predCore) combine(op string, right predCore) predCore {
	return predCore{write: combineNode(p.write, op, right.write), local: p.local && right.local}
}

//go:noinline
func combineNode(left node, op string, right node) node {
	return func(c *compiler, s string) {
		c.writeByte('(')
		left.render(c, s)
		c.writeString(op)
		right.render(c, s)
		c.writeByte(')')
	}
}

func (p predCore) and(right predCore) predCore {
	both := p.combine(" AND ", right)
	if !both.local {
		a, b := p.rowFilter(), right.rowFilter()
		switch {
		case a == nil:
			both.partial = b
		case b == nil:
			both.partial = a
		default:
			both.partial = combineNode(a, " AND ", b)
		}
	}
	// Compose visitors so chaining AND never copies a growing list of fields.
	left, next := p.eachEquality, right.eachEquality
	if left != nil || next != nil {
		both.eachEquality = func(yield func(assignCore)) bool {
			a := left != nil && left(yield)
			b := next != nil && next(yield)
			return a && b
		}
	}
	return both
}

//go:noinline
func (p predCore) not() predCore {
	return predCore{write: notNode(p.write), local: p.local}
}

//go:noinline
func notNode(inner node) node {
	return func(c *compiler, s string) {
		c.writeString("NOT (")
		inner.render(c, s)
		c.writeByte(')')
	}
}

//go:noinline
func (p predCore) withEquality(a assignCore) predCore {
	p.local = true
	p.eachEquality = func(yield func(assignCore)) bool { yield(a); return true }
	return p
}

func (p predCore) rowFilter() node {
	if p.local {
		return p.write
	}
	return p.partial
}

// Predicate is a typed boolean expression for a single source.
type Predicate[T any] struct{ core predCore }

func (p Predicate[T]) And(right Predicate[T]) Predicate[T] {
	return Predicate[T]{core: p.core.and(right.core)}
}
func (p Predicate[T]) Or(right Predicate[T]) Predicate[T] {
	return Predicate[T]{core: p.core.combine(" OR ", right.core)}
}
func (p Predicate[T]) Not() Predicate[T] { return Predicate[T]{core: p.core.not()} }

//go:noinline
func columnNode(name string) node {
	return func(c *compiler, s string) { c.qualified(s, name) }
}

func field[T, V any](f Field[T, V]) node {
	if f == nil {
		return missingOperand
	}
	return columnNode(Name(f))
}

func (col Column[T, V]) compare(op string, rhs node) Predicate[T] {
	return Predicate[T]{core: predCore{write: comparison(columnNode(string(col)), op, rhs), local: true}}
}

func (col Column[T, V]) Eq(v V) Predicate[T] {
	return Predicate[T]{core: predCore{write: comparison(columnNode(string(col)), " = ", value(v))}.withEquality(assignCore{name: string(col), value: v})}
}
func (col Column[T, V]) Ne(v V) Predicate[T] { return col.compare(" <> ", value(v)) }
func (col Column[T, V]) EqColumn(other Field[T, V]) Predicate[T] {
	return col.compare(" = ", field(other))
}
func (col Column[T, V]) NeColumn(other Field[T, V]) Predicate[T] {
	return col.compare(" <> ", field(other))
}
func (col Column[T, V]) IsNull() Predicate[T] {
	return Predicate[T]{core: predCore{write: comparison(columnNode(string(col)), " IS NULL", nil)}.withEquality(assignCore{name: string(col)})}
}
func (col Column[T, V]) IsNotNull() Predicate[T] { return col.compare(" IS NOT NULL", nil) }

func (col Column[T, V]) In(values ...V) Predicate[T] {
	return col.Expr().In(values...)
}
func (col Column[T, V]) NotIn(values ...V) Predicate[T] {
	return col.Expr().NotIn(values...)
}
func (e Expr[T, V]) In(values ...V) Predicate[T]    { return e.membership(false, values) }
func (e Expr[T, V]) NotIn(values ...V) Predicate[T] { return e.membership(true, values) }
func (col Expr[T, V]) membership(negated bool, values []V) Predicate[T] {
	params := make([]node, len(values))
	for i, v := range values {
		params[i] = col.param(v)
	}
	p := inParamsPred(col.write, negated, params)
	p.local = col.local
	return Predicate[T]{core: p}
}

func inParamsPred(left node, negated bool, params []node) predCore {
	if len(params) == 0 {
		return predCore{write: emptyMembership(left, negated)}
	}
	op := " IN "
	if negated {
		op = " NOT IN "
	}
	return predCore{write: comparison(left, op, listNode(params))}
}

//go:noinline
func listNode(params []node) node {
	return func(c *compiler, s string) {
		c.writeByte('(')
		c.list(s, params, ", ")
		c.writeByte(')')
	}
}

//go:noinline
func inQueryPred(left node, p projectedQuery) predCore {
	return predCore{write: comparison(left, " IN (", func(c *compiler, _ string) {
		p.write(c)
		c.writeByte(')')
	})}
}

func (col Column[T, V]) InQuery(p Projection[V]) Predicate[T] {
	return Predicate[T]{core: inQueryPred(columnNode(string(col)), p.projectedQuery)}
}
func (e Expr[T, V]) NotInQuery(p Projection[V]) Predicate[T] { return e.InQuery(p).Not() }
func (e Expr[T, V]) InQuery(p Projection[V]) Predicate[T] {
	return Predicate[T]{core: inQueryPred(e.write, p.projectedQuery)}
}

// Ordered adds inequalities and inclusive ranges to [Column].
// Use [Column.Asc] or [Column.Desc] to order the results.
type Ordered[T, V any] struct{ Column[T, V] }

func (col Ordered[T, V]) Gt(v V) Predicate[T]                  { return col.compare(" > ", value(v)) }
func (col Ordered[T, V]) Gte(v V) Predicate[T]                 { return col.compare(" >= ", value(v)) }
func (col Ordered[T, V]) Lt(v V) Predicate[T]                  { return col.compare(" < ", value(v)) }
func (col Ordered[T, V]) Lte(v V) Predicate[T]                 { return col.compare(" <= ", value(v)) }
func (col Ordered[T, V]) GtColumn(v Field[T, V]) Predicate[T]  { return col.compare(" > ", field(v)) }
func (col Ordered[T, V]) GteColumn(v Field[T, V]) Predicate[T] { return col.compare(" >= ", field(v)) }
func (col Ordered[T, V]) LtColumn(v Field[T, V]) Predicate[T]  { return col.compare(" < ", field(v)) }
func (col Ordered[T, V]) LteColumn(v Field[T, V]) Predicate[T] { return col.compare(" <= ", field(v)) }
func (col Ordered[T, V]) Between(low, high V) Predicate[T] {
	return col.Expr().Between(low, high)
}
func (col Expr[T, V]) Between(low, high V) Predicate[T] {
	p := betweenPred(col.write, col.param(low), col.param(high))
	p.local = col.local
	return Predicate[T]{core: p}
}

//go:noinline
func betweenPred(left, a, b node) predCore {
	return predCore{write: comparison(left, " BETWEEN ", func(c *compiler, s string) {
		a(c, s)
		c.writeString(" AND ")
		b(c, s)
	})}
}

type Text[T any] struct{ Ordered[T, string] }

func TextColumn[T any](name string) Text[T] {
	return Text[T]{Ordered[T, string]{Column[T, string](name)}}
}

func (col Text[T]) Like(pattern string) Predicate[T]  { return col.compare(" LIKE ", value(pattern)) }
func (col Text[T]) ILike(pattern string) Predicate[T] { return col.compare(" ILIKE ", value(pattern)) }

type Array[T, V any] struct{ Column[T, []V] }

//go:noinline
func anyPred(left, right node) predCore {
	return predCore{write: func(c *compiler, s string) {
		c.postgresOnly("ANY")
		left.render(c, s)
		c.writeString(" = ANY (")
		right.render(c, s)
		c.writeByte(')')
	}}
}

func (col Array[T, V]) Contains(v V) Predicate[T] {
	return Predicate[T]{core: func() predCore { p := anyPred(value(v), columnNode(string(col.Column))); p.local = true; return p }()}
}

type orderCore struct {
	write      node
	dir, nulls string
	column     string
}

type Order[T any] struct{ core orderCore }

// Asc sorts by this column in ascending order.
func (col Column[T, V]) Asc() Order[T] {
	return Order[T]{core: orderCore{write: columnNode(string(col)), dir: " ASC", column: string(col)}}
}

// Desc sorts by this column in descending order. Pass another column to
// Order to break ties.
//
//	Products.Order(Products.InventoryCount.Desc(), Products.ID.Asc())
func (col Column[T, V]) Desc() Order[T] {
	return Order[T]{core: orderCore{write: columnNode(string(col)), dir: " DESC", column: string(col)}}
}

// CursorColumn reports the plain base column and direction. Expressions,
// joined references and explicit NULL ordering have no cursor column.
func (o Order[T]) CursorColumn() (name string, descending bool) {
	if o.core.nulls != "" {
		return "", false
	}
	return o.core.column, o.core.dir == " DESC"
}

// Assignment distinguishes omission from an explicit value or SQL NULL.
type Assignment[T any] struct{ core assignCore }

func (a Assignment[T]) Name() string { return a.core.name }
func (a Assignment[T]) Value() any   { return a.core.value }
func (col Column[T, V]) Set(v V) Assignment[T] {
	return Assignment[T]{core: assignCore{name: string(col), value: v}}
}
func (col Column[T, V]) Null() Assignment[T] {
	return Assignment[T]{core: assignCore{name: string(col)}}
}

// SetPtr assigns SQL NULL for nil and the pointed-to value otherwise.
func (col Column[T, V]) SetPtr(v *V) Assignment[T] {
	if v == nil {
		return col.Null()
	}
	return col.Set(*v)
}

// Name returns the database identifier of a typed column.
func Name[T any](field Target[T]) string { return field.target(nil) }

// Name returns the database column name.
func (col Column[T, V]) Name() string { return string(col) }

// FieldName and FieldType implement model.TypedField[Row, V] when the row tag
// is *Row.
func (col Column[T, V]) FieldName(T) string { return string(col) }
func (Column[T, V]) FieldType(V)            {}

// Validate even discarded operands. An invalid NOT IN must never widen a
// write to WHERE TRUE. Keep discarded bind slots out of the real statement.
//
//go:noinline
func emptyMembership(left node, negated bool) node {
	return func(c *compiler, source string) {
		probe := compiler{dialect: c.dialect}
		left.render(&probe, source)
		if probe.err != nil {
			c.err = probe.err
			return
		}
		if negated {
			c.writeString("TRUE")
		} else {
			c.writeString("FALSE")
		}
	}
}

func unwrapPreds[T any](ps []Predicate[T]) []predCore {
	out := make([]predCore, len(ps))
	for i, p := range ps {
		out[i] = p.core
	}
	return out
}

func wrapPreds[T any](ps []predCore) []Predicate[T] {
	if len(ps) == 0 {
		return nil
	}
	out := make([]Predicate[T], len(ps))
	for i, p := range ps {
		out[i] = Predicate[T]{core: p}
	}
	return out
}

func unwrapOrders[T any](os []Order[T]) []orderCore {
	out := make([]orderCore, len(os))
	for i, o := range os {
		out[i] = o.core
	}
	return out
}

func wrapOrders[T any](os []orderCore) []Order[T] {
	if len(os) == 0 {
		return nil
	}
	out := make([]Order[T], len(os))
	for i, o := range os {
		out[i] = Order[T]{core: o}
	}
	return out
}

func unwrapAssigns[T any](as []Assignment[T]) []assignCore {
	out := make([]assignCore, len(as))
	for i, a := range as {
		out[i] = a.core
	}
	return out
}

func wrapAssigns[T any](as []assignCore) []Assignment[T] {
	if len(as) == 0 {
		return nil
	}
	out := make([]Assignment[T], len(as))
	for i, a := range as {
		out[i] = Assignment[T]{core: a}
	}
	return out
}

func missingAssignNode(c *compiler, _ string) {
	c.err = errors.New("arel: missing assignment expression")
}

func defaultAssignNode(c *compiler, _ string) {
	c.postgresOnly("per-column DEFAULT")
	c.writeString("DEFAULT")
}

type rawTarget[T any] string

func (r rawTarget[T]) target(*T) string { return string(r) }

// ColumnTerm references a column by name without instantiating a typed Column.
func ColumnTerm[T any](name string) Term[T]     { return rawTerm[T]{columnNode(name)} }
func ColumnTarget[T any](name string) Target[T] { return rawTarget[T](name) }
func ColumnExpr[T any](name string) Expr[T, any] {
	return Expr[T, any]{write: columnNode(name), local: true}
}
func ColumnEqual[T any](name string, v any) Predicate[T] {
	return Predicate[T]{core: predCore{write: comparison(columnNode(name), " = ", value(v))}.withEquality(assignCore{name: name, value: v})}
}
func ColumnAsc[T any](name string) Order[T] {
	return Order[T]{core: orderCore{write: columnNode(name), dir: " ASC", column: name}}
}
func ColumnSet[T any](name string, v any) Assignment[T] {
	return Assignment[T]{core: assignCore{name: name, value: v}}
}
func assignmentTerm[T any](v Term[T]) node {
	var write node
	if v != nil {
		write = v.term(nil)
	}
	if write == nil {
		write = missingAssignNode
	}
	return write
}
func ColumnSetTerm[T any](name string, v Term[T]) Assignment[T] {
	return Assignment[T]{core: assignCore{name: name, expression: assignmentTerm(v)}}
}
func ColumnSetExcluded[T any](name string) Assignment[T] {
	return Assignment[T]{core: assignCore{name: name, expression: refNode("excluded", name)}}
}
func ColumnSameAsExcluded[T any](name string) Predicate[T] {
	return Predicate[T]{core: predCore{write: comparison(columnNode(name), " IS NOT DISTINCT FROM ", refNode("excluded", name))}}
}
func ColumnIncrement[T any](name string, delta int64) Assignment[T] {
	return Assignment[T]{core: assignCore{name: name, expression: binaryExpression(columnNode(name), " + ", value(delta))}}
}
func ColumnSetWhen[T any](name string, unchanged Predicate[T], fallback Term[T]) Assignment[T] {
	return Assignment[T]{core: assignCore{name: name, expression: caseFinishNode([]node{caseWhen(unchanged.core.write, columnNode(name))}, assignmentTerm(fallback))}}
}
func ColumnSetKey[T any](name string, arg Argument) Assignment[T] {
	return Assignment[T]{core: assignCore{name: name, expression: keyValueNode(arg)}}
}
func ColumnEqualKey[T any](name string, arg Argument) Predicate[T] {
	return Predicate[T]{core: predCore{write: comparison(columnNode(name), " = ", keyValueNode(arg))}}
}
func ForeignKeyJoinEqual[T any](parentSource, parentCol, childSource, childCol string) Predicate[T] {
	return Predicate[T]{core: fkEqualPred(keyNode(parentSource, parentCol), keyNode(childSource, childCol))}
}
func RefAliasTerm[T any](source, col, alias string) Term[T] {
	return rawTerm[T]{aliasNode(refNode(source, col), alias)}
}
