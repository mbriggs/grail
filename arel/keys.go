package arel

import (
	"fmt"
	"slices"
	"strconv"
)

func (a Argument) appendSQL(c *compiler) {
	c.bind(a.value)
	if c.dialect == SQLite {
		return
	}
	c.WriteString("::")
	c.qualified(a.schema, a.name)
}

// WhereKey matches one complete key in its original PostgreSQL types.
func (q Select[T]) WhereKey(columns []string, key []Argument) Select[T] {
	return q.WhereKeyFrom("", columns, key)
}

// WhereKeyFrom matches the columns of an explicitly joined source.
func (q Select[T]) WhereKeyFrom(source string, columns []string, key []Argument) Select[T] {
	var foreign []string
	if source == "" {
		foreign = columns
	}
	return q.WhereAssociationKey(source, columns, key, foreign)
}

// WhereAssociationKey keeps the child columns for creation when SQLite
// needs a parent join to apply the referenced key's collation and affinity.
func (q Select[T]) WhereAssociationKey(source string, columns []string, key []Argument, foreign []string) Select[T] {
	if len(key) == 0 || len(key) != len(columns) || foreign != nil && len(foreign) != len(key) {
		q.incompleteKey = true
		return q.Where(Column[T, int]("").In())
	}
	for i, col := range columns {
		arg := key[i]
		p := keyColumn[T](source, col).compare(" = ", func(c *compiler, _ string) { arg.appendSQL(c) })
		if foreign != nil {
			a := Column[T, any](foreign[i]).Set(arg.value)
			if source == "" {
				p = p.withEquality(a)
			} else {
				p.eachEquality = func(yield func(Assignment[T], node)) bool { yield(a, nil); return true }
			}
		}
		q = q.Where(p)
	}
	return q
}

// MatchKeys projects each key's zero-based position before the target record.
// PostgreSQL compares complete tuples, including collated and non-comparable keys.
func (q Select[T]) MatchKeys(columns []string, keys [][]Argument) (string, []any, error) {
	return q.MatchKeysFrom("", columns, keys)
}

func keyColumn[T any](source, name string) Expr[T, any] {
	col := Column[T, any](name)
	if source != "" {
		return Ref[T](source, col)
	}
	return col.Expr()
}

// MatchKeysFrom attaches positions using key columns of a joined source.
func (q Select[T]) MatchKeysFrom(source string, columns []string, keys [][]Argument) (string, []any, error) {
	return q.MatchKeysFor(PostgreSQL, source, columns, keys)
}

// KeyPage reports the expected number of results and the first requested
// key to send. Explicit ordering pages the matching rows in SQL. Otherwise
// the caller slices the input keys and restores their order after the read.
func (q Select[T]) KeyPage(size int) (query Select[T], start, count int, err error) {
	if !q.validBounds() || size < 0 {
		return q, 0, 0, fmt.Errorf("arel: negative key page bound")
	}
	if q.offset != nil {
		start = min(*q.offset, size)
	}
	count = size - start
	if q.limit != nil {
		count = min(count, *q.limit)
	}
	if q.Ordered() {
		return q, 0, count, nil
	}
	q.offset, q.limit = nil, nil
	return q, start, count, nil
}

// MatchKeysFor preserves SQLite's generated projection order. SQLite names
// VALUES columns column1, column2, ... and disallows an alias column list.
func (q Select[T]) MatchKeysFor(d Dialect, source string, columns []string, keys [][]Argument, collations ...string) (string, []any, error) {
	if len(keys) == 0 || len(columns) == 0 {
		return "", nil, fmt.Errorf("empty key batch")
	}
	for _, key := range keys {
		if len(key) != len(columns) {
			return "", nil, fmt.Errorf("expected %d key parts, got %d", len(columns), len(key))
		}
	}
	alias := "_grail_keys"
	for q.qualifier() == alias || source == alias {
		alias += "_"
	}
	position := "n"
	if d == SQLite {
		position = "column1"
	}
	project := q.projects
	if len(project) == 0 {
		project = nodes([]Term[T]{AllColumns[T]()})
	}
	slot := Ref[T](alias, Column[T, int](position))
	q.projects = append([]node{slot.write}, project...)
	// Each returned model belongs to one requested key. PostgreSQL cannot
	// infer that dependency across the VALUES join.
	if d == PostgreSQL && len(q.group) > 0 {
		q = q.GroupBy(slot)
	}
	j := Join[T]{kind: " JOIN ", source: func(c *compiler) {
		c.WriteString("(VALUES ")
		for i, key := range keys {
			if i > 0 {
				c.WriteString(", ")
			}
			c.WriteByte('(')
			c.WriteString(strconv.Itoa(i))
			for _, arg := range key {
				c.WriteString(", ")
				arg.appendSQL(c)
			}
			c.WriteByte(')')
		}
		c.WriteString(") AS ")
		c.ident(alias)
		if d == SQLite {
			return
		}
		c.WriteString("(n")
		for i := range columns {
			c.WriteString(", k" + strconv.Itoa(i))
		}
		c.WriteByte(')')
	}}
	for i, col := range columns {
		left := keyColumn[T](source, col)
		if i < len(collations) && collations[i] != "" {
			left = SQLiteCollate(left, collations[i])
		}
		name := "k" + strconv.Itoa(i)
		if d == SQLite {
			name = "column" + strconv.Itoa(i+2)
		}
		right := Column[T, any](name)
		j.conditions = append(j.conditions, left.EqExpr(Ref[T](alias, right)))
	}
	return q.Join(j).BuildFor(d)
}

// KeyValue binds one component of a referenced key in its original SQL type.
func KeyValue[T any](arg Argument) Expr[T, any] {
	return Expr[T, any]{write: func(c *compiler, _ string) { arg.appendSQL(c) }}
}

// InTuples compares every key as a unit. Each position is a separate
// parameter so PostgreSQL can infer its type from the corresponding column.
func InTuples[T any](columns []Expr[T, any], keys [][]any) Predicate[T] {
	if len(columns) == 0 {
		return InvalidPredicate[T](fmt.Errorf("arel: missing tuple columns"))
	}
	for i, col := range columns {
		if col.write == nil {
			return InvalidPredicate[T](fmt.Errorf("arel: invalid tuple column %d", i+1))
		}
	}
	if len(keys) == 0 {
		return columns[0].In()
	}
	fields := append([]Expr[T, any](nil), columns...)
	var params []any
	for _, key := range keys {
		if len(key) != len(fields) {
			return InvalidPredicate[T](fmt.Errorf("arel: expected %d tuple fields, got %d", len(fields), len(key)))
		}
		params = append(params, key...)
	}
	if len(fields) == 1 {
		return fields[0].In(params...)
	}
	return Predicate[T]{write: func(c *compiler, s string) {
		c.WriteByte('(')
		for i, field := range fields {
			if i > 0 {
				c.WriteString(", ")
			}
			field.write(c, s)
		}
		c.WriteString(") IN (")
		if c.dialect == SQLite {
			c.WriteString("VALUES ")
		}
		for i := 0; i < len(params); i += len(fields) {
			if i != 0 {
				c.WriteString(", ")
			}
			c.WriteByte('(')
			for j := range fields {
				if j != 0 {
					c.WriteString(", ")
				}
				c.bind(params[i+j])
			}
			c.WriteByte(')')
		}
		c.WriteByte(')')
	}}
}

// AssociationCount counts matching rows for the current outer row. The
// correlation belongs inside the scoped query so DISTINCT applies per owner.
func AssociationCount[T, R any](q Select[R], source string, parent, foreign []string) Expr[T, int64] {
	parent, foreign = slices.Clone(parent), slices.Clone(foreign)
	return Expr[T, int64]{write: func(c *compiler, outer string) {
		if len(parent) == 0 || len(parent) != len(foreign) || outer == "" || outer == source {
			c.err = fmt.Errorf("arel: expected a reverse association with complete parent keys")
			return
		}
		child := q
		// A self-reference needs a separate qualifier for the inner row.
		if child.qualifier() == outer {
			alias := "_grail_child"
			for alias == outer || alias == source {
				alias += "_"
			}
			child = child.As(alias)
		}
		for i, key := range parent {
			child = child.Where(ForeignKeyEqual(keyColumn[R](outer, key), keyColumn[R](source, foreign[i])))
		}
		c.WriteByte('(')
		child.appendCount(c)
		c.WriteByte(')')
	}}
}

// InvalidPredicate propagates a scope construction error to statement compilation.
func InvalidPredicate[T any](err error) Predicate[T] {
	return Predicate[T]{write: func(c *compiler, _ string) {
		if err == nil {
			c.err = fmt.Errorf("arel: invalid predicate")
		} else {
			c.err = err
		}
	}}
}

// InKeyQuery compares a complete key against a result set. The derived table
// keeps the inner query's page and DISTINCT ON selection intact. Skip NULL
// identities so negating this predicate cannot poison every comparison.
func InKeyQuery[T any](fields []Expr[T, any], src Source[T]) Predicate[T] {
	if len(fields) == 0 || src == nil {
		return InvalidPredicate[T](fmt.Errorf("arel: missing key or source"))
	}
	q := src.Query()
	if !q.validBounds() {
		return InvalidPredicate[T](fmt.Errorf("arel: negative key query bound"))
	}
	if q.limit == nil && q.offset == nil && len(q.distinctOn) == 0 {
		q.order = nil
	}
	inner := Derived(q, "_grail_excluded")
	var terms []Term[T]
	for _, field := range fields {
		if field.write == nil {
			return InvalidPredicate[T](fmt.Errorf("arel: missing key column"))
		}
		terms = append(terms, field)
		inner = inner.Where(field.IsNotNull())
	}
	inner = inner.Project(terms...)
	return keyMembership(nodes(terms), inner)
}

func keyMembership[T any](columns []node, inner Select[T]) Predicate[T] {
	return Predicate[T]{write: func(c *compiler, s string) {
		c.WriteByte('(')
		c.list(s, columns, ", ")
		c.WriteString(") IN (")
		inner.appendSQL(c)
		c.WriteByte(')')
	}}
}
