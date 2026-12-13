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
	return col.compare(" LIKE ", value(pattern))
}
func (col SQLiteText[T]) Upper() Expr[T, string] {
	return Expr[T, string]{write: callNode("", "upper", []node{columnNode(string(col.Column))})}
}
func (col SQLiteText[T]) Lower() Expr[T, string] {
	return Expr[T, string]{write: callNode("", "lower", []node{columnNode(string(col.Column))})}
}

//go:noinline
func fkEqualPred(parent, child node) predCore {
	return predCore{write: func(c *compiler, s string) {
		parent.render(c, s)
		c.foreignKeyOperator()
		child.render(c, s)
	}}
}

func (c *compiler) foreignKeyOperator() {
	c.WriteString(" = ")
	if c.dialect == SQLite {
		c.WriteByte('+')
	}
}

// ForeignKeyEqual keeps the parent on the left for collation. SQLite's unary
// plus removes the child's affinity so only the parent coerces the value.
func ForeignKeyEqual[T any](parent, child Expr[T, any]) Predicate[T] {
	return Predicate[T]{core: fkEqualPred(parent.write, child.write)}
}

//go:noinline
func (q selectCore) joinParent(table, src string, keys, foreign []string) (selectCore, string) {
	if table == "" || len(keys) == 0 || len(keys) != len(foreign) {
		q.filters = append(slices.Clip(q.filters), invalidPredCore(errors.New("arel: incomplete parent key")))
		return q, ""
	}
	alias := "_grail_parent"
	for strings.EqualFold(alias, q.qualifier()) || strings.EqualFold(alias, src) {
		alias += "_"
	}
	conds := make([]predCore, len(keys))
	for i, col := range keys {
		conds[i] = fkEqualPred(keyNode(alias, col), keyNode(src, foreign[i]))
	}
	j := joinOnCore(selectCore{from: source{name: table}}, alias, conds)
	j.parent = true
	q.joins = append(q.joins[:len(q.joins):len(q.joins)], j)
	return q, alias
}

// JoinParent exposes canonical referenced keys for reverse association loads.
func (q Select[T]) JoinParent(table, source string, keys, foreign []string) (Select[T], string) {
	core, alias := q.core.joinParent(table, source, keys, foreign)
	return Select[T]{core: core}, alias
}

//go:noinline
func referencesPred(table string, keys, foreign []string, args []Argument) predCore {
	if table == "" || len(keys) == 0 || len(keys) != len(foreign) || len(keys) != len(args) {
		return invalidPredCore(errors.New("arel: incomplete parent key"))
	}
	keys, foreign, args = slices.Clone(keys), slices.Clone(foreign), slices.Clone(args)
	p := predCore{write: parentReference(table, keys, foreign, args)}
	p.eachEquality = func(yield func(assignCore, node)) bool {
		for i, col := range foreign {
			yield(assignCore{name: col, value: args[i].value}, nil)
		}
		return true
	}
	return p
}

//go:noinline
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

// References matches the actual referenced row inside the child statement.
// A child column may use a different collation or affinity. Creation inherits
// the supplied key values under the corresponding child column names.
func References[T any](table string, keys, foreign []string, args []Argument) Predicate[T] {
	return Predicate[T]{core: referencesPred(table, keys, foreign, args)}
}

//go:noinline
func sqliteCollateNode(expr node, name string) node {
	return func(c *compiler, s string) {
		c.sqliteOnly("SQLite COLLATE")
		c.WriteByte('(')
		expr.render(c, s)
		c.WriteString(" COLLATE ")
		c.ident(name)
		c.WriteByte(')')
	}
}

// SQLiteCollate applies a named SQLite collation to both ordering and comparison.
func SQLiteCollate[T, V any](expr Expr[T, V], name string) Expr[T, V] {
	return Expr[T, V]{write: sqliteCollateNode(expr.write, name)}
}
