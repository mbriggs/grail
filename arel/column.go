package arel

// Column is relative to the current source. Its qualifier is resolved when
// compiling, so a table, alias and function can share the same column set.
type Column[T, V any] string

// Field accepts columns and specialized columns with the same row and value types.
type Field[T, V any] interface {
	column() Column[T, V]
	Expr() Expr[T, V]
}

func (c Column[T, V]) column() Column[T, V] { return c }

// Predicate is a typed boolean expression for a single source.
type Predicate[T any] struct {
	write node
	// Visit conjunctive equalities with their creation value and, when
	// independent of joins, their original base-table comparison. Return
	// true when equalities cover the whole predicate.
	eachEquality func(func(Assignment[T], node)) bool
}

func (p Predicate[T]) combine(op string, right Predicate[T]) Predicate[T] {
	return Predicate[T]{write: func(c *compiler, s string) {
		c.WriteByte('(')
		p.write.render(c, s)
		c.WriteString(op)
		right.write.render(c, s)
		c.WriteByte(')')
	}}
}

func (p Predicate[T]) And(right Predicate[T]) Predicate[T] {
	both := p.combine(" AND ", right)
	// Compose visitors so chaining AND never copies a growing list of fields.
	left, next := p.eachEquality, right.eachEquality
	if left != nil || next != nil {
		both.eachEquality = func(yield func(Assignment[T], node)) bool {
			a := left != nil && left(yield)
			b := next != nil && next(yield)
			return a && b
		}
	}
	return both
}
func (p Predicate[T]) Or(right Predicate[T]) Predicate[T] { return p.combine(" OR ", right) }
func (p Predicate[T]) Not() Predicate[T] {
	return Predicate[T]{write: func(c *compiler, s string) {
		c.WriteString("NOT (")
		p.write.render(c, s)
		c.WriteByte(')')
	}}
}

// Operands render identifiers or bound values, never caller-provided SQL.
func (col Column[T, V]) compare(op string, rhs func(*compiler, string)) Predicate[T] {
	return col.Expr().compare(op, rhs)
}

func field[T, V any](f Field[T, V]) func(*compiler, string) {
	name := string(f.column())
	return func(c *compiler, s string) { c.qualified(s, name) }
}

func (col Column[T, V]) Eq(v V) Predicate[T] {
	return col.compare(" = ", value(v)).withEquality(col.Set(v))
}
func (col Column[T, V]) Ne(v V) Predicate[T] { return col.compare(" <> ", value(v)) }
func (col Column[T, V]) EqColumn(other Field[T, V]) Predicate[T] {
	return col.compare(" = ", field(other))
}
func (col Column[T, V]) NeColumn(other Field[T, V]) Predicate[T] {
	return col.compare(" <> ", field(other))
}
func (col Column[T, V]) IsNull() Predicate[T] {
	return col.compare(" IS NULL", nil).withEquality(col.Null())
}
func (col Column[T, V]) IsNotNull() Predicate[T] { return col.compare(" IS NOT NULL", nil) }

func (col Column[T, V]) In(values ...V) Predicate[T]    { return col.Expr().In(values...) }
func (col Column[T, V]) NotIn(values ...V) Predicate[T] { return col.Expr().NotIn(values...) }
func (e Expr[T, V]) In(values ...V) Predicate[T]        { return e.membership(false, values) }
func (e Expr[T, V]) NotIn(values ...V) Predicate[T]     { return e.membership(true, values) }
func (col Expr[T, V]) membership(negated bool, values []V) Predicate[T] {
	params := make([]node, len(values))
	for i, v := range values {
		params[i] = col.param(v)
	}
	return col.inParams(negated, params)
}

func (col Expr[T, V]) inParams(negated bool, params []node) Predicate[T] {
	if len(params) == 0 {
		return Predicate[T]{write: emptyMembership(col.write, negated)}
	}
	op := " IN "
	if negated {
		op = " NOT IN "
	}
	return col.compare(op, func(c *compiler, _ string) {
		c.WriteByte('(')
		c.list("", params, ", ")
		c.WriteByte(')')
	})
}

func (col Column[T, V]) InQuery(p Projection[V]) Predicate[T] {
	return col.Expr().InQuery(p)
}
func (e Expr[T, V]) NotInQuery(p Projection[V]) Predicate[T] { return e.InQuery(p).Not() }

//go:noinline
func (e Expr[T, V]) InQuery(p Projection[V]) Predicate[T] {
	return e.compare(" IN (", func(c *compiler, _ string) { p.write(c); c.WriteByte(')') })
}

// Ordered adds inequalities and inclusive ranges.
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
	a, b := col.param(low), col.param(high)
	return col.compare(" BETWEEN ", func(c *compiler, s string) { a(c, s); c.WriteString(" AND "); b(c, s) })
}

type Text[T any] struct{ Ordered[T, string] }

func TextColumn[T any](name string) Text[T] {
	return Text[T]{Ordered[T, string]{Column[T, string](name)}}
}

func (col Text[T]) Like(pattern string) Predicate[T]  { return col.compare(" LIKE ", value(pattern)) }
func (col Text[T]) ILike(pattern string) Predicate[T] { return col.compare(" ILIKE ", value(pattern)) }

type Array[T, V any] struct{ Column[T, []V] }

func (col Array[T, V]) Contains(v V) Predicate[T] {
	param := value(v)
	return Predicate[T]{write: func(c *compiler, s string) {
		c.postgresOnly("ANY")
		param(c, s)
		c.WriteString(" = ANY (")
		c.qualified(s, string(col.Column))
		c.WriteByte(')')
	}}
}

type Order[T any] struct {
	write      node
	dir, nulls string
	column     string
}

func (col Column[T, V]) Asc() Order[T] {
	return Order[T]{write: col.Expr().write, dir: " ASC", column: string(col)}
}
func (col Column[T, V]) Desc() Order[T] {
	return Order[T]{write: col.Expr().write, dir: " DESC", column: string(col)}
}

// CursorColumn reports the plain base column and direction. Expressions,
// joined references and explicit NULL ordering have no cursor column.
func (o Order[T]) CursorColumn() (name string, descending bool) {
	if o.nulls != "" {
		return "", false
	}
	return o.column, o.dir == " DESC"
}

// Assignment distinguishes omission from an explicit value or SQL NULL.
type Assignment[T any] struct {
	name       string
	value      any
	expression node
}

func (a Assignment[T]) Name() string           { return a.name }
func (a Assignment[T]) Value() any             { return a.value }
func (col Column[T, V]) Set(v V) Assignment[T] { return Assignment[T]{name: string(col), value: v} }
func (col Column[T, V]) Null() Assignment[T]   { return Assignment[T]{name: string(col)} }

// SetPtr assigns SQL NULL for nil and the pointed-to value otherwise.
func (col Column[T, V]) SetPtr(v *V) Assignment[T] {
	if v == nil {
		return col.Null()
	}
	return col.Set(*v)
}

// Name returns the database identifier of a typed column.
func Name[T any](field Target[T]) string { return field.target(nil) }

// FieldName and FieldType make columns usable as typed form and validation fields.
func (col Column[T, V]) FieldName(*T) string { return string(col) }
func (Column[T, V]) FieldType(V)             {}

// Validate even discarded operands. An invalid NOT IN must never widen a
// write to WHERE TRUE. Keep discarded bind slots out of the real statement.
func emptyMembership(left node, negated bool) node {
	return func(c *compiler, source string) {
		probe := compiler{dialect: c.dialect}
		left.render(&probe, source)
		if probe.err != nil {
			c.err = probe.err
			return
		}
		if negated {
			c.WriteString("TRUE")
		} else {
			c.WriteString("FALSE")
		}
	}
}
