package sqlcore

import (
	"errors"
	"slices"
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

// Glob matches a SQLite glob pattern. PostgreSQL rejects it at build time.
func (col Text[T]) Glob(pattern string) Predicate[T] {
	return col.compare(" GLOB ", value(pattern))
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
	c.writeString(" = ")
	if c.dialect == SQLite {
		c.writeByte('+')
	}
}

func (q selectCore) joinParent(table, src string, keys, foreign []string) (selectCore, string) {
	if table == "" || len(keys) == 0 || len(keys) != len(foreign) {
		q.filters = append(slices.Clip(q.filters), invalidPredCore(errors.New("arel: incomplete parent key")))
		return q, ""
	}
	alias := q.freeAlias(SQLite, "_grail_parent", src)
	conds := make([]predCore, len(keys))
	for i, col := range keys {
		conds[i] = fkEqualPred(keyNode(alias, col), keyNode(src, foreign[i]))
	}
	j := joinOnCore(selectCore{from: tableSource("", table)}, alias, conds)
	j.parent = true
	q.joins = append(q.joins[:len(q.joins):len(q.joins)], j)
	return q, alias
}

// JoinParent exposes canonical referenced keys for reverse association loads.
func JoinParent[T any](q Select[T], table, source string, keys, foreign []string) (Select[T], string) {
	core, alias := q.core.joinParent(table, source, keys, foreign)
	return Select[T]{core: core}, alias
}

func referencesPred(table string, keys, foreign []string, args []Argument) predCore {
	if table == "" || len(keys) == 0 || len(keys) != len(foreign) || len(keys) != len(args) {
		return invalidPredCore(errors.New("arel: incomplete parent key"))
	}
	keys, foreign, args = slices.Clone(keys), slices.Clone(foreign), slices.Clone(args)
	p := predCore{write: parentReference(table, keys, foreign, args)}
	p.eachEquality = func(yield func(assignCore)) bool {
		for i, col := range foreign {
			yield(assignCore{name: col, value: args[i].value})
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
		if c.dialect.sameAlias(alias, outer) {
			alias += "_"
		}
		c.writeString("EXISTS (SELECT 1 FROM ")
		c.ident(table)
		c.writeString(" AS ")
		c.ident(alias)
		c.writeString(" WHERE ")
		for i, col := range keys {
			if i > 0 {
				c.writeString(" AND ")
			}
			c.qualified(alias, col)
			c.writeString(" = ")
			args[i].bindOnce(c)
			c.writeString(" AND ")
			c.qualified(alias, col)
			c.foreignKeyOperator()
			c.qualified(outer, foreign[i])
		}
		c.writeByte(')')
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
		c.writeByte('(')
		expr.render(c, s)
		c.writeString(" COLLATE ")
		c.ident(name)
		c.writeByte(')')
	}
}

// SQLiteCollate applies a named SQLite collation to both ordering and comparison.
func SQLiteCollate[T, V any](expr Expr[T, V], name string) Expr[T, V] {
	return Expr[T, V]{write: sqliteCollateNode(expr.write, name)}
}
