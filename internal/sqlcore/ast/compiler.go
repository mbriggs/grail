// Package ast implements SQL rendering and query transformations without model types.
package ast

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/internal/assert"
)

// Dialect controls syntax during traversal, including nested queries.
type Dialect uint8

const (
	PostgreSQL Dialect = iota
	SQLite
)

func (c *Compiler) result() (string, []any, error) {
	if c.err != nil {
		return "", nil, c.err
	}
	if c.dialect != PostgreSQL && c.dialect != SQLite {
		return "", nil, fmt.Errorf("arel: unknown dialect %d", c.dialect)
	}
	assert.Equal(c.highest, len(c.args), "arel: placeholder count differs from arguments")
	return c.sql.String(), c.args, nil
}

func (c *Compiler) postgresOnly(feature string) {
	if c.dialect == SQLite && c.err == nil {
		c.err = fmt.Errorf("arel: SQLite does not support %s", feature)
	}
}

func (c *Compiler) sqliteOnly(feature string) {
	if c.dialect == PostgreSQL && c.err == nil {
		c.err = fmt.Errorf("arel: PostgreSQL does not support %s", feature)
	}
}

func (c *Compiler) slot(n int) {
	assert.That(n > 0 && n <= c.highest+1, "arel: non-contiguous parameter")
	c.highest = max(c.highest, n)
	if c.dialect == SQLite {
		c.writeByte('?')
	} else {
		c.writeByte('$')
	}
	c.writeString(strconv.Itoa(n))
}

// Compiler collects SQL and arguments for one statement. Only the final
// traversal decides the parameter numbers, including inside subqueries.
type Compiler struct {
	slots   map[*any]int
	err     error
	sql     strings.Builder
	args    []any
	highest int
	dialect Dialect
	inline  bool                      // writes values into the SQL, for a partial index
	rowOnly bool                      // inside an expression about one row
	levels  []func(alias string) bool // sources of the subqueries around it, outermost first
	reads   []aggregateReads
}

// strings.Builder only writes to memory. Its write methods always succeed.
func (c *Compiler) writeString(s string) { _, _ = c.sql.WriteString(s) }

func (c *Compiler) writeByte(b byte) { _ = c.sql.WriteByte(b) }

// truth writes a constant condition. On SQLite the words TRUE and FALSE can
// name columns.
func (c *Compiler) truth(value bool) {
	switch {
	case c.dialect == SQLite && value:
		c.writeString("1 = 1")
	case c.dialect == SQLite:
		c.writeString("1 = 0")
	case value:
		c.writeString("TRUE")
	default:
		c.writeString("FALSE")
	}
}

func (c *Compiler) bind(value any) {
	if c.inline {
		c.literal(value)
		return
	}
	if c.dialect == SQLite {
		value = SQLiteArgument(value)
	}
	c.args = append(c.args, value)
	c.slot(len(c.args))
}

func (c *Compiler) ident(name string) {
	// SQLite permits a quoted empty name. Neither engine can send NUL
	// inside a SQL identifier, even when quoted.
	if c.err == nil && (name == "" && c.dialect == PostgreSQL || strings.IndexByte(name, 0) >= 0) {
		c.err = fmt.Errorf("arel: invalid SQL identifier %q", name)
		return
	}
	c.writeByte('"')
	c.writeString(strings.ReplaceAll(name, `"`, `""`))
	c.writeByte('"')
}

func (c *Compiler) qualified(source, name string) {
	c.qualifier(source)
	c.ident(name)
}

func (c *Compiler) AllColumns(source string) {
	c.qualifier(source)
	c.writeByte('*')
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

func (c *Compiler) qualifier(source string) {
	if source != "" {
		c.ident(source)
		c.writeByte('.')
	}
}

// Argument is a bound value cast to a schema-qualified PostgreSQL type.
type Argument struct {
	value        any
	schema, name string
}

// Arg snapshots binary keys so reusing a row buffer cannot retarget a scope.
func Arg(schema, name string, value any) Argument {
	if key, ok := value.([]byte); ok {
		value = bytes.Clone(key)
	}
	return Argument{schema: schema, name: name, value: value}
}

type Source struct {
	Schema, Name                      string
	Arguments                         []Argument
	Function, explicitEmpty, ReadOnly bool
}

func TableSource(schema, name string) Source {
	return Source{Schema: schema, Name: name, explicitEmpty: name == ""}
}

func (s Source) appendSQL(c *Compiler) {
	// SQLite permits From("", ""), but a zero Select has no source.
	if s.Name == "" && !s.explicitEmpty && !s.Function {
		MissingSource(c)
		return
	}
	c.qualified(s.Schema, s.Name)
	if !s.Function {
		return
	}
	c.writeByte('(')
	for i, arg := range s.Arguments {
		if i > 0 {
			c.writeString(", ")
		}
		arg.appendSQL(c)
	}
	c.writeByte(')')
}

// PostgreSQL compares GROUP BY expressions structurally. Rendering a reused
// parameter as two different slots would make otherwise identical terms differ.
// Key by expression identity, never by value (two equal values can need different casts).
func (c *Compiler) bindOnce(p *any) {
	if c.inline { // A literal has no slot to share.
		c.bind(*p)
		return
	}
	if i, ok := c.slots[p]; ok {
		c.slot(i)
		return
	}
	if c.slots == nil {
		c.slots = make(map[*any]int)
	}
	c.bind(*p)
	c.slots[p] = len(c.args)
}

//go:noinline
func Value(v any) Node {
	return func(c *Compiler, _ string) { c.bindOnce(&v) }
}
