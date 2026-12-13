package arel

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// A few widely instantiated builders use go:noinline so the compiler
// can reuse their closures across callers. Measure changes with
// bin/bench-compile and BenchmarkQuery before moving these boundaries.
type node func(*compiler, string)

func missingOperand(c *compiler, _ string) {
	if c.err == nil {
		c.err = errors.New("arel: missing SQL operand")
	}
}

// render is for required nodes. Optional parts such as ELSE and the
// right side of IS NULL use nil to mean absent.
func (n node) render(c *compiler, source string) {
	if n == nil {
		missingOperand(c, source)
		return
	}
	n(c, source)
}

// A supplied but empty value must never look like an omitted operand.
func operand[T, V any](v Value[T, V]) node {
	if v != nil {
		if n := v.Expr().write; n != nil {
			return n
		}
	}
	return missingOperand
}

// Term is an expression in the current row scope. Project can mix value types.
type Term[T any] interface{ term(*T) node }

// Value preserves the result type through composition.
type Value[T, V any] interface {
	Term[T]
	Expr() Expr[T, V]
}

type Expr[T, V any] struct {
	write node
	// A DATE and a timestamp can have the same Go type but different
	// literal encodings. Only operations preserving the result type inherit it.
	literal func(V) node
}

func (e Expr[T, V]) param(v V) node {
	if e.literal != nil {
		return e.literal(v)
	}
	return value(v)
}

func (e Expr[T, V]) inherit(result Expr[T, V]) Expr[T, V] {
	result.literal = e.literal
	return result
}

func (e Expr[T, V]) term(*T) node     { return e.write }
func (e Expr[T, V]) Expr() Expr[T, V] { return e }
func (p Predicate[T]) term(*T) node   { return p.write }
func (col Column[T, V]) term(*T) node { return col.Expr().write }

//go:noinline
func (col Column[T, V]) Expr() Expr[T, V] {
	return Expr[T, V]{write: func(c *compiler, s string) { c.qualified(s, string(col)) }}
}

// Ref makes an explicitly qualified reference in another row scope, for
// example a joined column or the outer column of a correlated subquery.
func Ref[T, R, V any](alias string, f Field[R, V]) Expr[T, V] {
	name := string(f.column())
	return Expr[T, V]{literal: f.Expr().literal, write: func(c *compiler, _ string) { c.qualified(alias, name) }}
}

// Bind adds a typed parameter for use outside column comparisons. CASE and
// standalone projections otherwise infer text for unknown parameters.
func Bind[T, V any](v V) Expr[T, V] {
	param := value(v)
	var cast string
	switch any(v).(type) {
	case string:
		cast = "::text"
	case time.Time:
		cast = "::timestamptz"
	case int16:
		cast = "::smallint"
	case int32:
		cast = "::integer"
	case int, int64:
		cast = "::bigint"
	case bool:
		cast = "::boolean"
	case float32:
		cast = "::real"
	case float64:
		cast = "::double precision"
	case []byte:
		cast = "::bytea"
	default:
		return Expr[T, V]{write: param}
	}
	return Expr[T, V]{write: func(c *compiler, s string) {
		param(c, s)
		if c.dialect == PostgreSQL {
			c.WriteString(cast)
		}
	}}
}

// BindAs gives values such as UUIDs, enums and numeric an explicit type.
func BindAs[T, V any](schema, typ string, v V) Expr[T, V] {
	param := value(v)
	return Expr[T, V]{write: func(c *compiler, s string) {
		c.postgresOnly("BindAs")
		param(c, s)
		c.WriteString("::")
		c.qualified(schema, typ)
	}}
}

// Raw interleaves trusted SQL fragments and bind parameters. Supply one more
// fragment than values. SQL text is never searched for placeholder characters.
func Raw[T, V any](parts []string, args ...any) Expr[T, V] {
	if len(parts) != len(args)+1 {
		panic("arel.Raw: expected one more SQL fragment than arguments")
	}
	parts = slices.Clone(parts)
	params := make([]node, len(args))
	for i, v := range args {
		params[i] = value(v)
	}
	return Expr[T, V]{write: func(c *compiler, _ string) {
		c.WriteByte('(')
		c.WriteString(parts[0])
		for i, param := range params {
			param(c, "")
			c.WriteString(parts[i+1])
		}
		c.WriteByte(')')
	}}
}

func nodes[T any](ts []Term[T]) []node {
	out := make([]node, len(ts))
	for i, t := range ts {
		if t != nil {
			out[i] = t.term(nil)
		}
	}
	return out
}
func (c *compiler) list(s string, items []node, sep string) {
	for i, n := range items {
		if i != 0 {
			c.WriteString(sep)
		}
		n.render(c, s)
	}
}

// Call quotes the function name. Use CallIn for schema-qualified functions.
func Call[T, V any](name string, args ...Term[T]) Expr[T, V] { return CallIn[T, V]("", name, args...) }
func CallIn[T, V any](schema, name string, args ...Term[T]) Expr[T, V] {
	items := nodes(args)
	return Expr[T, V]{write: func(c *compiler, s string) {
		c.qualified(schema, name)
		c.WriteByte('(')
		c.list(s, items, ", ")
		c.WriteByte(')')
	}}
}

//go:noinline
func (e Expr[T, V]) As(name string) Term[T] {
	return Expr[T, V]{write: func(c *compiler, s string) { e.write.render(c, s); c.WriteString(" AS "); c.ident(name) }}
}
func (col Column[T, V]) As(name string) Term[T] { return col.Expr().As(name) }
func (p Predicate[T]) As(name string) Term[T]   { return Expr[T, bool]{write: p.write}.As(name) }
func (e Expr[T, V]) Asc() Order[T]              { return Order[T]{write: e.write, dir: " ASC"} }
func (e Expr[T, V]) Desc() Order[T]             { return Order[T]{write: e.write, dir: " DESC"} }
func (o Order[T]) NullsFirst() Order[T]         { o.nulls = " NULLS FIRST"; return o }
func (o Order[T]) NullsLast() Order[T]          { o.nulls = " NULLS LAST"; return o }

func (e Expr[T, V]) compare(op string, rhs node) Predicate[T] {
	return Predicate[T]{write: comparison(e.write, op, rhs)}
}

//go:noinline
func comparison(left node, op string, rhs node) node {
	return func(c *compiler, s string) {
		switch op {
		case " GLOB ":
			c.sqliteOnly("GLOB")
		case " ILIKE ", " ~ ", " ~* ", " @> ", " <@ ", " && ", " -|- ", " ? ", " ?| ", " ?& ", " @@ ":
			c.postgresOnly(strings.TrimSpace(op))
		}
		left.render(c, s)
		c.WriteString(op)
		if rhs != nil {
			rhs(c, s)
		}
		if op == " LIKE " && c.dialect == SQLite {
			c.WriteString(` ESCAPE '\'`)
		}
	}
}
func (e Expr[T, V]) Eq(v V) Predicate[T]                { return e.compare(" = ", e.param(v)) }
func (e Expr[T, V]) Ne(v V) Predicate[T]                { return e.compare(" <> ", e.param(v)) }
func (e Expr[T, V]) Gt(v V) Predicate[T]                { return e.compare(" > ", e.param(v)) }
func (e Expr[T, V]) Gte(v V) Predicate[T]               { return e.compare(" >= ", e.param(v)) }
func (e Expr[T, V]) Lt(v V) Predicate[T]                { return e.compare(" < ", e.param(v)) }
func (e Expr[T, V]) Lte(v V) Predicate[T]               { return e.compare(" <= ", e.param(v)) }
func (e Expr[T, V]) EqExpr(v Value[T, V]) Predicate[T]  { return e.compare(" = ", operand(v)) }
func (e Expr[T, V]) NeExpr(v Value[T, V]) Predicate[T]  { return e.compare(" <> ", operand(v)) }
func (e Expr[T, V]) GtExpr(v Value[T, V]) Predicate[T]  { return e.compare(" > ", operand(v)) }
func (e Expr[T, V]) GteExpr(v Value[T, V]) Predicate[T] { return e.compare(" >= ", operand(v)) }
func (e Expr[T, V]) LtExpr(v Value[T, V]) Predicate[T]  { return e.compare(" < ", operand(v)) }
func (e Expr[T, V]) LteExpr(v Value[T, V]) Predicate[T] { return e.compare(" <= ", operand(v)) }
func (e Expr[T, V]) IsNull() Predicate[T]               { return e.compare(" IS NULL", nil) }
func (e Expr[T, V]) IsNotNull() Predicate[T]            { return e.compare(" IS NOT NULL", nil) }
func (col Column[T, V]) IsDistinctFrom(v V) Predicate[T] {
	return col.compare(" IS DISTINCT FROM ", value(v))
}
func (col Column[T, V]) IsNotDistinctFrom(v V) Predicate[T] {
	return col.compare(" IS NOT DISTINCT FROM ", value(v))
}

func (e Expr[T, V]) binary(op string, v node) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(e.write, op, v)}
}

//go:noinline
func binaryExpression(left node, op string, v node) node {
	return func(c *compiler, s string) {
		if op == " #> " || op == " #>> " {
			c.postgresOnly("JSONB path")
		}
		c.WriteByte('(')
		left.render(c, s)
		c.WriteString(op)
		v(c, s)
		c.WriteByte(')')
	}
}
func (e Expr[T, V]) Add(v V) Expr[T, V]               { return e.binary(" + ", value(v)) }
func (e Expr[T, V]) Sub(v V) Expr[T, V]               { return e.binary(" - ", value(v)) }
func (e Expr[T, V]) Mul(v V) Expr[T, V]               { return e.binary(" * ", value(v)) }
func (e Expr[T, V]) Div(v V) Expr[T, V]               { return e.binary(" / ", value(v)) }
func (e Expr[T, V]) AddExpr(v Value[T, V]) Expr[T, V] { return e.binary(" + ", operand(v)) }
func (e Expr[T, V]) SubExpr(v Value[T, V]) Expr[T, V] { return e.binary(" - ", operand(v)) }
func (e Expr[T, V]) MulExpr(v Value[T, V]) Expr[T, V] { return e.binary(" * ", operand(v)) }
func (e Expr[T, V]) DivExpr(v Value[T, V]) Expr[T, V] { return e.binary(" / ", operand(v)) }

//go:noinline
func (e Expr[T, V]) Coalesce(v Value[T, V]) Expr[T, V] {
	other := operand(v)
	return Expr[T, V]{literal: e.literal, write: func(c *compiler, s string) {
		c.WriteString("COALESCE(")
		e.write.render(c, s)
		c.WriteString(", ")
		other(c, s)
		c.WriteByte(')')
	}}
}
func (col Column[T, V]) Coalesce(v Value[T, V]) Expr[T, V] { return col.Expr().Coalesce(v) }

func (col Text[T]) Lower() Expr[T, string]              { return Call[T, string]("lower", col) }
func (col Text[T]) Upper() Expr[T, string]              { return Call[T, string]("upper", col) }
func (col Text[T]) Concat(v string) Expr[T, string]     { return col.Expr().binary(" || ", value(v)) }
func (col Text[T]) Matches(pattern string) Predicate[T] { return col.compare(" ~ ", value(pattern)) }
func (col Text[T]) MatchesFold(pattern string) Predicate[T] {
	return col.compare(" ~* ", value(pattern))
}

type Cases[T, V any] struct{ branches []node }

func Case[T, V any](p Predicate[T], v V) Cases[T, V]       { return Cases[T, V]{}.When(p, v) }
func (b Cases[T, V]) When(p Predicate[T], v V) Cases[T, V] { return b.WhenExpr(p, Bind[T](v)) }
func (b Cases[T, V]) WhenExpr(p Predicate[T], v Value[T, V]) Cases[T, V] {
	b.branches = append(slices.Clip(b.branches), caseWhen(p.write, operand(v)))
	return b
}

func caseWhen(condition, result node) node {
	return func(c *compiler, s string) {
		c.WriteString(" WHEN ")
		condition.render(c, s)
		c.WriteString(" THEN ")
		result(c, s)
	}
}
func (b Cases[T, V]) Else(v V) Expr[T, V] { return b.ElseExpr(Bind[T](v)) }
func (b Cases[T, V]) ElseExpr(v Value[T, V]) Expr[T, V] {
	return b.finish(operand(v))
}

// End omits ELSE, producing NULL for unmatched rows.
func (b Cases[T, V]) End() Expr[T, V] { return b.finish(nil) }
func (b Cases[T, V]) finish(other node) Expr[T, V] {
	if len(b.branches) == 0 {
		panic("arel.Case: at least one WHEN is required")
	}
	return Expr[T, V]{write: func(c *compiler, s string) {
		c.WriteString("CASE")
		c.list(s, b.branches, "")
		if other != nil {
			c.WriteString(" ELSE ")
			other(c, s)
		}
		c.WriteString(" END")
	}}
}

func (e Expr[T, V]) Like(pattern string) Predicate[T]    { return e.compare(" LIKE ", value(pattern)) }
func (e Expr[T, V]) ILike(pattern string) Predicate[T]   { return e.compare(" ILIKE ", value(pattern)) }
func (e Expr[T, V]) Matches(pattern string) Predicate[T] { return e.compare(" ~ ", value(pattern)) }
func (e Expr[T, V]) MatchesFold(pattern string) Predicate[T] {
	return e.compare(" ~* ", value(pattern))
}
func (e Expr[T, V]) IsDistinctFromExpr(v Value[T, V]) Predicate[T] {
	return e.compare(" IS DISTINCT FROM ", operand(v))
}
func (e Expr[T, V]) IsNotDistinctFromExpr(v Value[T, V]) Predicate[T] {
	return e.compare(" IS NOT DISTINCT FROM ", operand(v))
}
func (e Expr[T, V]) IsDistinctFrom(v V) Predicate[T] {
	return e.compare(" IS DISTINCT FROM ", e.param(v))
}
func (e Expr[T, V]) IsNotDistinctFrom(v V) Predicate[T] {
	return e.compare(" IS NOT DISTINCT FROM ", e.param(v))
}
func (e Expr[T, V]) Lag() Expr[T, V]  { return e.inherit(Call[T, V]("lag", e)) }
func (e Expr[T, V]) Lead() Expr[T, V] { return e.inherit(Call[T, V]("lead", e)) }
