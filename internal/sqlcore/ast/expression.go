package ast

import (
	"errors"
	"slices"
	"strings"
	"time"
)

type Node func(*Compiler, string)

func MissingOperand(c *Compiler, _ string) {
	if c.err == nil {
		c.err = errors.New("arel: missing SQL operand")
	}
}

// render is for required nodes. Optional parts such as ELSE and the
// right side of IS NULL use nil to mean absent.
func (n Node) render(c *Compiler, source string) {
	if n == nil {
		MissingOperand(c, source)
		return
	}
	n(c, source)
}

//go:noinline
func RefNode(alias, name string) Node {
	return func(c *Compiler, _ string) { c.reference(alias); c.qualified(alias, name) }
}

func BindNode(v any) Node {
	param := Value(v)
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
	return func(c *Compiler, s string) {
		param(c, s)
		if c.dialect == PostgreSQL {
			c.writeString(cast)
		}
	}
}

//go:noinline
func BindAsNode(schema, typ string, v any) Node {
	param := Value(v)
	return func(c *Compiler, s string) {
		c.postgresOnly("BindAs")
		param(c, s)
		c.writeString("::")
		c.qualified(schema, typ)
	}
}

func RawNode(parts []string, args []any) Node {
	if len(parts) != len(args)+1 {
		//grail:panic preserve the constructor contract for invalid API usage
		panic("arel.Raw: expected one more SQL fragment than arguments")
	}
	parts = slices.Clone(parts)
	params := make([]Node, len(args))
	for i, v := range args {
		params[i] = Value(v)
	}
	return func(c *Compiler, _ string) {
		c.writeByte('(')
		c.writeString(parts[0])
		for i, param := range params {
			param(c, "")
			c.writeString(parts[i+1])
		}
		c.writeByte(')')
	}
}

func (c *Compiler) list(s string, items []Node, sep string) {
	for i, n := range items {
		if i != 0 {
			c.writeString(sep)
		}
		n.render(c, s)
	}
}

//go:noinline
func CallNode(schema, name string, items []Node) Node {
	return func(c *Compiler, s string) {
		c.qualified(schema, name)
		c.writeByte('(')
		c.list(s, items, ", ")
		c.writeByte(')')
	}
}

//go:noinline
func AliasNode(inner Node, name string) Node {
	return func(c *Compiler, s string) {
		inner.render(c, s)
		c.writeString(" AS ")
		c.ident(name)
	}
}

//go:noinline
func Comparison(left Node, op string, rhs Node) Node {
	return func(c *Compiler, s string) {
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

//go:noinline
func BinaryExpression(left Node, op string, v Node) Node {
	return func(c *Compiler, s string) {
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

//go:noinline
func CoalesceNode(left, right Node) Node {
	return func(c *Compiler, s string) {
		c.writeString("COALESCE(")
		left.render(c, s)
		c.writeString(", ")
		right.render(c, s)
		c.writeByte(')')
	}
}

//go:noinline
func CaseWhen(condition, result Node) Node {
	return func(c *Compiler, s string) {
		c.writeString(" WHEN ")
		condition.render(c, s)
		c.writeString(" THEN ")
		result(c, s)
	}
}

//go:noinline
func CaseFinishNode(branches []Node, other Node) Node {
	if len(branches) == 0 {
		return MissingOperand
	}
	return func(c *Compiler, s string) {
		c.writeString("CASE")
		c.list(s, branches, "")
		if other != nil {
			c.writeString(" ELSE ")
			other(c, s)
		}
		c.writeString(" END")
	}
}
