package arel

import (
	"errors"
	"slices"
	"strings"
	"time"
)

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
	return requiredExpr(v).write
}

func requiredExpr[T, V any](v Value[T, V]) Expr[T, V] {
	if v != nil {
		if e := v.Expr(); e.write != nil {
			return e
		}
	}
	return Expr[T, V]{write: missingOperand}
}

// Term is an expression in the current row scope. Project can mix value types.
type Term[T any] interface{ term(*T) node }

type rawTerm[T any] struct{ write node }

func (r rawTerm[T]) term(*T) node { return r.write }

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
	// A direct column or a bound parameter can be evaluated again on the
	// target of a grouped write. Derived expressions start unmarked.
	local bool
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
func (p Predicate[T]) term(*T) node   { return p.core.write }
func (col Column[T, V]) term(*T) node { return columnNode(string(col)) }
func (col Column[T, V]) Expr() Expr[T, V] {
	return Expr[T, V]{write: columnNode(string(col)), local: true}
}

//go:noinline
func refNode(alias, name string) node {
	return func(c *compiler, _ string) { c.qualified(alias, name) }
}

// Ref makes an explicitly qualified reference in another row scope, for
// example a joined column or the outer column of a correlated subquery.
func Ref[T, R, V any](alias string, f Field[R, V]) Expr[T, V] {
	if f == nil {
		return Expr[T, V]{write: missingOperand}
	}
	return Expr[T, V]{literal: f.literalEncoder(), write: refNode(alias, Name(f))}
}

func bindNode(v any) node {
	param := value(v)
	var cast string
	switch v.(type) {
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
		return param
	}
	return func(c *compiler, s string) {
		param(c, s)
		if c.dialect == PostgreSQL {
			c.writeString(cast)
		}
	}
}

// Bind adds a typed parameter for use outside column comparisons. CASE and
// standalone projections otherwise infer text for unknown parameters.
func Bind[T, V any](v V) Expr[T, V] { return Expr[T, V]{write: bindNode(v), local: true} }

//go:noinline
func bindAsNode(schema, typ string, v any) node {
	param := value(v)
	return func(c *compiler, s string) {
		c.postgresOnly("BindAs")
		param(c, s)
		c.writeString("::")
		c.qualified(schema, typ)
	}
}

// BindAs gives values such as UUIDs, enums and numeric an explicit type.
func BindAs[T, V any](schema, typ string, v V) Expr[T, V] {
	return Expr[T, V]{write: bindAsNode(schema, typ, v), local: true}
}

func rawNode(parts []string, args []any) node {
	if len(parts) != len(args)+1 {
		//grail:panic preserve the constructor contract for invalid API usage
		panic("arel.Raw: expected one more SQL fragment than arguments")
	}
	parts = slices.Clone(parts)
	params := make([]node, len(args))
	for i, v := range args {
		params[i] = value(v)
	}
	return func(c *compiler, _ string) {
		c.writeByte('(')
		c.writeString(parts[0])
		for i, param := range params {
			param(c, "")
			c.writeString(parts[i+1])
		}
		c.writeByte(')')
	}
}

// Raw interleaves trusted SQL fragments and bind parameters. Supply one more
// fragment than values. SQL text is never searched for placeholder characters.
func Raw[T, V any](parts []string, args ...any) Expr[T, V] {
	return Expr[T, V]{write: rawNode(parts, args)}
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
			c.writeString(sep)
		}
		n.render(c, s)
	}
}

//go:noinline
func callNode(schema, name string, items []node) node {
	return func(c *compiler, s string) {
		c.qualified(schema, name)
		c.writeByte('(')
		c.list(s, items, ", ")
		c.writeByte(')')
	}
}

// Call quotes the function name. Use CallIn for schema-qualified functions.
func Call[T, V any](name string, args ...Term[T]) Expr[T, V] { return CallIn[T, V]("", name, args...) }
func CallIn[T, V any](schema, name string, args ...Term[T]) Expr[T, V] {
	return Expr[T, V]{write: callNode(schema, name, nodes(args))}
}

//go:noinline
func aliasNode(inner node, name string) node {
	return func(c *compiler, s string) {
		inner.render(c, s)
		c.writeString(" AS ")
		c.ident(name)
	}
}

func (e Expr[T, V]) As(name string) Term[T] { return rawTerm[T]{aliasNode(e.write, name)} }
func (col Column[T, V]) As(name string) Term[T] {
	return rawTerm[T]{aliasNode(columnNode(string(col)), name)}
}
func (p Predicate[T]) As(name string) Term[T] { return rawTerm[T]{aliasNode(p.core.write, name)} }
func (e Expr[T, V]) Asc() Order[T]            { return Order[T]{core: orderCore{write: e.write, dir: " ASC"}} }
func (e Expr[T, V]) Desc() Order[T]           { return Order[T]{core: orderCore{write: e.write, dir: " DESC"}} }
func (o Order[T]) NullsFirst() Order[T]       { o.core.nulls = " NULLS FIRST"; return o }
func (o Order[T]) NullsLast() Order[T]        { o.core.nulls = " NULLS LAST"; return o }

func (e Expr[T, V]) compare(op string, rhs node) Predicate[T] {
	return Predicate[T]{core: predCore{write: comparison(e.write, op, rhs), local: e.local}}
}

func (e Expr[T, V]) compareExpr(op string, v Value[T, V]) Predicate[T] {
	right := requiredExpr(v)
	e.local = e.local && right.local
	return e.compare(op, right.write)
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
		c.writeString(op)
		if rhs != nil {
			rhs(c, s)
		}
		if op == " LIKE " && c.dialect == SQLite {
			c.writeString(` ESCAPE '\'`)
		}
	}
}
func (e Expr[T, V]) Eq(v V) Predicate[T]                { return e.compare(" = ", e.param(v)) }
func (e Expr[T, V]) Ne(v V) Predicate[T]                { return e.compare(" <> ", e.param(v)) }
func (e Expr[T, V]) Gt(v V) Predicate[T]                { return e.compare(" > ", e.param(v)) }
func (e Expr[T, V]) Gte(v V) Predicate[T]               { return e.compare(" >= ", e.param(v)) }
func (e Expr[T, V]) Lt(v V) Predicate[T]                { return e.compare(" < ", e.param(v)) }
func (e Expr[T, V]) Lte(v V) Predicate[T]               { return e.compare(" <= ", e.param(v)) }
func (e Expr[T, V]) EqExpr(v Value[T, V]) Predicate[T]  { return e.compareExpr(" = ", v) }
func (e Expr[T, V]) NeExpr(v Value[T, V]) Predicate[T]  { return e.compareExpr(" <> ", v) }
func (e Expr[T, V]) GtExpr(v Value[T, V]) Predicate[T]  { return e.compareExpr(" > ", v) }
func (e Expr[T, V]) GteExpr(v Value[T, V]) Predicate[T] { return e.compareExpr(" >= ", v) }
func (e Expr[T, V]) LtExpr(v Value[T, V]) Predicate[T]  { return e.compareExpr(" < ", v) }
func (e Expr[T, V]) LteExpr(v Value[T, V]) Predicate[T] { return e.compareExpr(" <= ", v) }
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
		c.writeByte('(')
		left.render(c, s)
		c.writeString(op)
		v(c, s)
		c.writeByte(')')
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
func coalesceNode(left, right node) node {
	return func(c *compiler, s string) {
		c.writeString("COALESCE(")
		left.render(c, s)
		c.writeString(", ")
		right.render(c, s)
		c.writeByte(')')
	}
}

func (e Expr[T, V]) Coalesce(v Value[T, V]) Expr[T, V] {
	other := requiredExpr(v)
	// As with CASE, a timestamp fallback makes the result a mixed type.
	if other.literal == nil {
		e.literal = nil
	}
	return Expr[T, V]{literal: e.literal, write: coalesceNode(e.write, other.write)}
}
func (col Column[T, V]) Coalesce(v Value[T, V]) Expr[T, V] {
	return Expr[T, V]{write: coalesceNode(columnNode(string(col)), operand(v))}
}

func (col Text[T]) Lower() Expr[T, string] {
	return Expr[T, string]{write: callNode("", "lower", []node{columnNode(string(col.Column))})}
}
func (col Text[T]) Upper() Expr[T, string] {
	return Expr[T, string]{write: callNode("", "upper", []node{columnNode(string(col.Column))})}
}
func (col Text[T]) Concat(v string) Expr[T, string] {
	return Expr[T, string]{write: binaryExpression(columnNode(string(col.Column)), " || ", value(v))}
}
func (col Text[T]) Matches(pattern string) Predicate[T] { return col.compare(" ~ ", value(pattern)) }
func (col Text[T]) MatchesFold(pattern string) Predicate[T] {
	return col.compare(" ~* ", value(pattern))
}

type Cases[T, V any] struct {
	literal  func(V) node
	branches []node
}

func Case[T, V any](p Predicate[T], v V) Cases[T, V]       { return Cases[T, V]{}.When(p, v) }
func (b Cases[T, V]) When(p Predicate[T], v V) Cases[T, V] { return b.WhenExpr(p, Bind[T](v)) }
func (b Cases[T, V]) WhenExpr(p Predicate[T], v Value[T, V]) Cases[T, V] {
	e := requiredExpr(v)
	// Only DATE expressions have a special encoder. Keep it when every
	// result is a date, including the implicit NULL of an omitted ELSE.
	if len(b.branches) == 0 || e.literal == nil {
		b.literal = e.literal
	}
	b.branches = append(slices.Clip(b.branches), caseWhen(p.core.write, e.write))
	return b
}

//go:noinline
func caseWhen(condition, result node) node {
	return func(c *compiler, s string) {
		c.writeString(" WHEN ")
		condition.render(c, s)
		c.writeString(" THEN ")
		result(c, s)
	}
}
func (b Cases[T, V]) Else(v V) Expr[T, V] { return b.ElseExpr(Bind[T](v)) }
func (b Cases[T, V]) ElseExpr(v Value[T, V]) Expr[T, V] {
	e := requiredExpr(v)
	if e.literal == nil {
		b.literal = nil
	}
	return b.finish(e.write)
}

//go:noinline
func caseFinishNode(branches []node, other node) node {
	if len(branches) == 0 {
		return missingOperand
	}
	return func(c *compiler, s string) {
		c.writeString("CASE")
		c.list(s, branches, "")
		if other != nil {
			c.writeString(" ELSE ")
			other(c, s)
		}
		c.writeString(" END")
	}
}

// End omits ELSE, producing NULL for unmatched rows.
func (b Cases[T, V]) End() Expr[T, V] { return b.finish(nil) }
func (b Cases[T, V]) finish(other node) Expr[T, V] {
	return Expr[T, V]{write: caseFinishNode(b.branches, other), literal: b.literal}
}

func (e Expr[T, V]) Like(pattern string) Predicate[T]    { return e.compare(" LIKE ", value(pattern)) }
func (e Expr[T, V]) ILike(pattern string) Predicate[T]   { return e.compare(" ILIKE ", value(pattern)) }
func (e Expr[T, V]) Matches(pattern string) Predicate[T] { return e.compare(" ~ ", value(pattern)) }
func (e Expr[T, V]) MatchesFold(pattern string) Predicate[T] {
	return e.compare(" ~* ", value(pattern))
}
func (e Expr[T, V]) IsDistinctFromExpr(v Value[T, V]) Predicate[T] {
	return e.compareExpr(" IS DISTINCT FROM ", v)
}
func (e Expr[T, V]) IsNotDistinctFromExpr(v Value[T, V]) Predicate[T] {
	return e.compareExpr(" IS NOT DISTINCT FROM ", v)
}
func (e Expr[T, V]) IsDistinctFrom(v V) Predicate[T] {
	return e.compare(" IS DISTINCT FROM ", e.param(v))
}
func (e Expr[T, V]) IsNotDistinctFrom(v V) Predicate[T] {
	return e.compare(" IS NOT DISTINCT FROM ", e.param(v))
}
func (e Expr[T, V]) Lag() Expr[T, V] {
	return e.inherit(Expr[T, V]{write: callNode("", "lag", []node{e.write})})
}
func (e Expr[T, V]) Lead() Expr[T, V] {
	return e.inherit(Expr[T, V]{write: callNode("", "lead", []node{e.write})})
}
