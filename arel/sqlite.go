package arel

import "time"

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
	rhs := value(pattern)
	return col.compare(" LIKE ", func(c *compiler, s string) {
		rhs(c, s)
		c.WriteString(` ESCAPE '\'`)
	})
}
func (col SQLiteText[T]) Upper() Expr[T, string] { return Call[T, string]("upper", col) }
func (col SQLiteText[T]) Lower() Expr[T, string] { return Call[T, string]("lower", col) }

// ForeignKeyEqual keeps the parent on the left for collation. SQLite's unary
// plus removes the child's affinity so only the parent coerces the value.
func ForeignKeyEqual[T any](parent, child Expr[T, any]) Predicate[T] {
	return parent.compare(" = ", func(c *compiler, s string) {
		if c.dialect == SQLite {
			c.WriteByte('+')
		}
		child.write.render(c, s)
	})
}

// JoinParent exposes canonical referenced keys for reverse association loads.
func (q Select[T]) JoinParent(table, source string, keys, foreign []string) (Select[T], string) {
	alias := "_grail_parent"
	for alias == q.qualifier() || alias == source {
		alias += "_"
	}
	j := JoinOnAs[T](From[T]("", table), alias)
	for i, col := range keys {
		j = j.And(ForeignKeyEqual(keyColumn[T](alias, col), keyColumn[T](source, foreign[i])))
	}
	j.parent = true
	return q.Join(j), alias
}

// References matches the actual referenced row inside the same DELETE that
// checks link cardinality. A child column may use a different collation.
func References[T any](table string, keys, foreign []string, args []Argument) Predicate[T] {
	return Predicate[T]{write: func(c *compiler, outer string) {
		alias := "_grail_parent"
		if alias == outer {
			alias += "_"
		}
		parent := From[T]("", table).As(alias).WhereKey(keys, args)
		for i, col := range keys {
			parent = parent.Where(ForeignKeyEqual(keyColumn[T](alias, col), keyColumn[T](outer, foreign[i])))
		}
		Exists[T](parent).write(c, outer)
	}}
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
