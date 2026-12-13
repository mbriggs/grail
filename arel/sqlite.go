package arel

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// SQLite compares timestamps as text. Match CURRENT_TIMESTAMP at whole
// seconds and Rails at microseconds, retaining Go precision when needed.
// Apply the same encoding to writes, predicates and cursor boundaries.
func sqliteArgument(value any) any {
	var at time.Time
	switch v := value.(type) {
	case time.Time:
		at = v
	case *time.Time:
		if v == nil {
			return nil
		}
		at = *v
	default:
		return value
	}
	layout := time.DateTime
	if ns := at.Nanosecond(); ns%1000 != 0 {
		layout += ".000000000"
	} else if ns != 0 {
		layout += ".000000"
	}
	return at.UTC().Format(layout)
}

// SQLiteText exposes SQLite's native pattern operators on text columns.
type SQLiteText[T any] struct{ Ordered[T, string] }

func SQLiteTextColumn[T any](name string) SQLiteText[T] {
	return SQLiteText[T]{Ordered[T, string]{Column[T, string](name)}}
}

func (col SQLiteText[T]) Glob(pattern string) Predicate[T] {
	return col.compare(" GLOB ", value(pattern))
}
func (col SQLiteText[T]) Like(pattern string) Predicate[T] {
	return col.Expr().Like(pattern)
}
func (col SQLiteText[T]) Upper() Expr[T, string] { return Call[T, string]("upper", col) }
func (col SQLiteText[T]) Lower() Expr[T, string] { return Call[T, string]("lower", col) }

// ForeignKeyEqual keeps the parent on the left for collation. SQLite's unary
// plus removes the child's affinity so only the parent coerces the value.
func ForeignKeyEqual[T any](parent, child Expr[T, any]) Predicate[T] {
	return Predicate[T]{write: func(c *compiler, s string) {
		parent.write.render(c, s)
		c.foreignKeyOperator()
		child.write.render(c, s)
	}}
}

func (c *compiler) foreignKeyOperator() {
	c.WriteString(" = ")
	if c.dialect == SQLite {
		c.WriteByte('+')
	}
}

// JoinParent exposes canonical referenced keys for reverse association loads.
func (q Select[T]) JoinParent(table, source string, keys, foreign []string) (Select[T], string) {
	if table == "" || len(keys) == 0 || len(keys) != len(foreign) {
		return q.Where(InvalidPredicate[T](errors.New("arel: incomplete parent key"))), ""
	}
	alias := "_grail_parent"
	for strings.EqualFold(alias, q.qualifier()) || strings.EqualFold(alias, source) {
		alias += "_"
	}
	j := JoinOnAs[T](From[T]("", table), alias)
	for i, col := range keys {
		j = j.And(ForeignKeyEqual(keyColumn[T](alias, col), keyColumn[T](source, foreign[i])))
	}
	j.parent = true
	return q.Join(j), alias
}

// References matches the actual referenced row inside the child statement.
// A child column may use a different collation or affinity. Creation inherits
// the supplied key values under the corresponding child column names.
func References[T any](table string, keys, foreign []string, args []Argument) Predicate[T] {
	if table == "" || len(keys) == 0 || len(keys) != len(foreign) || len(keys) != len(args) {
		return InvalidPredicate[T](errors.New("arel: incomplete parent key"))
	}
	keys, foreign, args = slices.Clone(keys), slices.Clone(foreign), slices.Clone(args)
	p := Predicate[T]{write: parentReference(table, keys, foreign, args)}
	p.eachEquality = func(yield func(Assignment[T], node)) bool {
		for i, col := range foreign {
			yield(Column[T, any](col).Set(args[i].value), nil)
		}
		return true
	}
	return p
}

func parentReference(table string, keys, foreign []string, args []Argument) node {
	return func(c *compiler, outer string) {
		if outer == "" {
			c.err = errors.New("arel: missing child source")
			return
		}
		alias := "_grail_parent"
		if strings.EqualFold(alias, outer) {
			alias += "_"
		}
		c.WriteString("EXISTS (SELECT 1 FROM ")
		c.ident(table)
		c.WriteString(" AS ")
		c.ident(alias)
		c.WriteString(" WHERE ")
		for i, col := range keys {
			if i > 0 {
				c.WriteString(" AND ")
			}
			c.qualified(alias, col)
			c.WriteString(" = ")
			args[i].appendSQL(c)
			c.WriteString(" AND ")
			c.qualified(alias, col)
			c.foreignKeyOperator()
			c.qualified(outer, foreign[i])
		}
		c.WriteByte(')')
	}
}

// SQLiteCollate applies a named SQLite collation to both ordering and comparison.
func SQLiteCollate[T, V any](expr Expr[T, V], name string) Expr[T, V] {
	return Expr[T, V]{write: func(c *compiler, s string) {
		c.sqliteOnly("SQLite COLLATE")
		c.WriteByte('(')
		expr.write.render(c, s)
		c.WriteString(" COLLATE ")
		c.ident(name)
		c.WriteByte(')')
	}}
}
