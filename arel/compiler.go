// Package arel builds typed SQL queries independently of models and drivers.
// The type parameter on Select and Column identifies the row a predicate belongs to.
package arel

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// Dialect controls syntax during traversal, including nested queries.
type Dialect uint8

const (
	PostgreSQL Dialect = iota
	SQLite
)

func (c *compiler) result() (string, []any, error) {
	if c.err != nil {
		return "", nil, c.err
	}
	if c.dialect != PostgreSQL && c.dialect != SQLite {
		return "", nil, fmt.Errorf("arel: unknown dialect %d", c.dialect)
	}
	return c.String(), c.args, nil
}

func (c *compiler) postgresOnly(feature string) {
	if c.dialect == SQLite && c.err == nil {
		c.err = fmt.Errorf("arel: SQLite does not support %s", feature)
	}
}

func (c *compiler) sqliteOnly(feature string) {
	if c.dialect == PostgreSQL && c.err == nil {
		c.err = fmt.Errorf("arel: PostgreSQL does not support %s", feature)
	}
}

func (c *compiler) slot(n int) {
	if c.dialect == SQLite {
		c.WriteByte('?')
	} else {
		c.WriteByte('$')
	}
	c.WriteString(strconv.Itoa(n))
}

// Every node in a statement writes to the same compiler. Only the final
// traversal decides the parameter numbers, including inside subqueries.
type compiler struct {
	strings.Builder
	dialect Dialect
	err     error
	args    []any
	slots   map[*parameter]int
}

func (c *compiler) bind(value any) {
	if c.dialect == SQLite {
		value = sqliteArgument(value)
	}
	c.args = append(c.args, value)
	c.slot(len(c.args))
}

func (c *compiler) ident(name string) {
	c.WriteByte('"')
	c.WriteString(strings.ReplaceAll(name, `"`, `""`))
	c.WriteByte('"')
}

func (c *compiler) qualified(source, name string) {
	c.qualifier(source)
	c.ident(name)
}

func (c *compiler) allColumns(source string) {
	c.qualifier(source)
	c.WriteByte('*')
}

// Quoted PostgreSQL names are case sensitive. SQLite folds ASCII even
// inside quotes, so an inner alias can shadow a differently cased owner.
func (d Dialect) sameAlias(a, b string) bool {
	if d != SQLite || len(a) != len(b) {
		return a == b
	}
	for i := 0; i < len(a); i++ {
		if asciiLower(a[i]) != asciiLower(b[i]) {
			return false
		}
	}
	return true
}

func asciiLower(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func (c *compiler) qualifier(source string) {
	if source != "" {
		c.ident(source)
		c.WriteByte('.')
	}
}

// Argument is a bound value cast to a schema-qualified PostgreSQL type.
type Argument struct {
	schema, name string
	value        any
}

// Arg snapshots binary keys so reusing a row buffer cannot retarget a scope.
func Arg(schema, name string, value any) Argument {
	if key, ok := value.([]byte); ok {
		value = bytes.Clone(key)
	}
	return Argument{schema, name, value}
}

type source struct {
	schema, name string
	function     bool
	arguments    []Argument
}

func (s source) appendSQL(c *compiler) {
	c.qualified(s.schema, s.name)
	if !s.function {
		return
	}
	c.WriteByte('(')
	for i, arg := range s.arguments {
		if i > 0 {
			c.WriteString(", ")
		}
		arg.appendSQL(c)
	}
	c.WriteByte(')')
}

// PostgreSQL compares GROUP BY expressions structurally. Rendering a reused
// parameter as two different slots would make otherwise identical terms differ.
// Key by expression identity, never by value (two equal values can need different casts).
type parameter struct{ v any }

//go:noinline
func value(v any) node {
	p := &parameter{v}
	return func(c *compiler, _ string) {
		if i, ok := c.slots[p]; ok {
			c.slot(i)
			return
		}
		if c.slots == nil {
			c.slots = make(map[*parameter]int)
		}
		c.bind(p.v)
		c.slots[p] = len(c.args)
	}
}
