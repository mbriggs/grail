package arel

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/mbriggs/grail/internal/keycmp"
)

// Equal compares the declared SQL type and the supplied Go value for
// key deduplication. Floating NaNs match. No database collation is applied.
func (a Argument) Equal(b Argument) bool {
	return a.schema == b.schema && a.name == b.name && keycmp.Equal(a.value, b.value)
}

func (a Argument) appendSQL(c *compiler) {
	c.bind(a.value)
	a.cast(c)
}

func (a *Argument) bindOnce(c *compiler) {
	c.bindOnce(&a.value)
	a.cast(c)
}

func (a Argument) cast(c *compiler) {
	if c.dialect == SQLite {
		return
	}
	c.WriteString("::")
	c.qualified(a.schema, a.name)
}

//go:noinline
func keyNode(src, name string) node {
	if src != "" {
		return refNode(src, name)
	}
	return columnNode(name)
}

func (q selectCore) whereAssociationKey(src string, columns []string, key []Argument, foreign []string) selectCore {
	if len(key) == 0 || len(key) != len(columns) || foreign != nil && len(foreign) != len(key) {
		q.incompleteKey = true
		q.filters = append(slices.Clip(q.filters), predCore{write: falseNode})
		return q
	}
	filters := slices.Clip(q.filters)
	for i, col := range columns {
		arg := key[i]
		p := predCore{write: comparison(keyNode(src, col), " = ", keyValueNode(arg))}
		if foreign != nil {
			a := assignCore{name: foreign[i], value: arg.value}
			if src == "" {
				p = p.withEquality(a)
			} else {
				p.eachEquality = func(yield func(assignCore)) bool { yield(a); return true }
			}
		}
		filters = append(filters, p)
	}
	q.filters = filters
	return q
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
	q.core = q.core.whereAssociationKey(source, columns, key, foreign)
	return q
}

// MatchKeys projects each key's zero-based position before the target record.
// PostgreSQL compares complete tuples, including collated and non-comparable keys.
func (q Select[T]) MatchKeys(columns []string, keys [][]Argument) (string, []any, error) {
	return q.core.matchKeysFor(PostgreSQL, "", columns, keys)
}

// MatchKeysFrom attaches positions using key columns of a joined source.
func (q Select[T]) MatchKeysFrom(source string, columns []string, keys [][]Argument) (string, []any, error) {
	return q.core.matchKeysFor(PostgreSQL, source, columns, keys)
}

func (q selectCore) keyPage(size int) (query selectCore, start, count int, err error) {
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
	if len(q.order) > 0 {
		return q, 0, count, nil
	}
	q.offset, q.limit = nil, nil
	return q, start, count, nil
}

// KeyPage reports the expected number of results and the first requested
// key to send. Explicit ordering pages the matching rows in SQL. Otherwise
// the caller slices the input keys and restores their order after the read.
func (q Select[T]) KeyPage(size int) (query Select[T], start, count int, err error) {
	core, start, count, err := q.core.keyPage(size)
	return Select[T]{core: core}, start, count, err
}

func (q selectCore) groupsBy(columns []string) bool {
	for _, name := range columns {
		if name == "" || !slices.ContainsFunc(q.group, func(term groupTerm) bool { return term.column == name }) {
			return false
		}
	}
	return true
}

func (q selectCore) matchKeysFor(d Dialect, src string, columns []string, keys [][]Argument, collations ...string) (string, []any, error) {
	if len(keys) == 0 || len(columns) == 0 {
		return "", nil, fmt.Errorf("empty key batch")
	}
	for _, key := range keys {
		if len(key) != len(columns) {
			return "", nil, fmt.Errorf("expected %d key parts, got %d", len(columns), len(key))
		}
	}
	alias := q.freeAlias(d, "_grail_keys", src)
	position := "n"
	if d == SQLite {
		position = "column1"
	}
	project := q.projects
	if len(project) == 0 {
		project = []node{(*compiler).allColumns}
	}
	slot := refNode(alias, position)
	q.projects = append([]node{slot}, project...)
	// Distinct requests can match one key under database equality.
	// Group them separately so the VALUES join cannot inflate aggregates.
	// SQLite also permits grouping across keys. Keep those groups intact.
	if len(q.group) > 0 && (d == PostgreSQL || src == "" && q.groupsBy(columns)) {
		q.group = append(slices.Clip(q.group), groupTerm{write: slot})
	}
	j := joinCore{kind: " JOIN ", alias: alias, source: func(c *compiler, alias string) {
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
		left := keyNode(src, col)
		if i < len(collations) && collations[i] != "" {
			left = sqliteCollateNode(left, collations[i])
		}
		name := "k" + strconv.Itoa(i)
		if d == SQLite {
			name = "column" + strconv.Itoa(i+2)
		}
		j.conditions = append(j.conditions, predCore{write: comparison(left, " = ", refNode(alias, name))})
	}
	q.joins = append(slices.Clip(q.joins), j)
	return q.buildFor(d)
}

// MatchKeysFor preserves SQLite's generated projection order. SQLite names
// VALUES columns column1, column2, ... and disallows an alias column list.
func (q Select[T]) MatchKeysFor(d Dialect, source string, columns []string, keys [][]Argument, collations ...string) (string, []any, error) {
	return q.core.matchKeysFor(d, source, columns, keys, collations...)
}

//go:noinline
func keyValueNode(arg Argument) node {
	return func(c *compiler, _ string) { arg.bindOnce(c) }
}

// KeyValue binds one component of a referenced key in its original SQL type.
func KeyValue[T any](arg Argument) Expr[T, any] {
	return Expr[T, any]{write: keyValueNode(arg), local: true}
}

func inTuplesPred(fields []node, keys [][]any) predCore {
	if len(fields) == 0 {
		return invalidPredCore(fmt.Errorf("arel: missing tuple columns"))
	}
	for i, col := range fields {
		if col == nil {
			return invalidPredCore(fmt.Errorf("arel: invalid tuple column %d", i+1))
		}
	}
	if len(keys) == 0 {
		return predCore{write: falseNode}
	}
	var params []any
	for _, key := range keys {
		if len(key) != len(fields) {
			return invalidPredCore(fmt.Errorf("arel: expected %d tuple fields, got %d", len(fields), len(key)))
		}
		params = append(params, key...)
	}
	if len(fields) == 1 {
		pnodes := make([]node, len(params))
		for i, v := range params {
			pnodes[i] = value(v)
		}
		return inParamsPred(fields[0], false, pnodes)
	}
	return predCore{write: func(c *compiler, s string) {
		c.WriteByte('(')
		for i, field := range fields {
			if i > 0 {
				c.WriteString(", ")
			}
			field(c, s)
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

// InTuples compares every key as a unit. Each position is a separate
// parameter so PostgreSQL can infer its type from the corresponding column.
func InTuples[T any](columns []Expr[T, any], keys [][]any) Predicate[T] {
	fields := make([]node, len(columns))
	for i, col := range columns {
		fields[i] = col.write
	}
	return Predicate[T]{core: inTuplesPred(fields, keys)}
}

//go:noinline
func assocCountNode(q selectCore, src string, owner, related []string, forward bool) node {
	owner, related = slices.Clone(owner), slices.Clone(related)
	return func(c *compiler, outer string) {
		if len(owner) == 0 || len(owner) != len(related) || outer == "" || c.dialect.sameAlias(outer, src) {
			c.err = fmt.Errorf("arel: expected complete association keys")
			return
		}
		if q.joinsAlias(c.dialect, outer) {
			c.err = fmt.Errorf("arel: association join shadows owner %q", outer)
			return
		}
		child := q
		// A self-reference needs a separate qualifier for the inner row.
		if c.dialect.sameAlias(child.qualifier(), outer) {
			child.alias = q.freeAlias(c.dialect, "_grail_child", src)
		}
		filters := slices.Clip(child.filters)
		for i, key := range owner {
			parent, referencing := keyNode(outer, key), keyNode(src, related[i])
			if forward {
				parent, referencing = referencing, parent
			}
			filters = append(filters, fkEqualPred(parent, referencing))
		}
		child.filters = filters
		c.WriteByte('(')
		child.appendCount(c)
		c.WriteByte(')')
	}
}

// AssociationCount counts matching rows for the current outer row. The
// correlation belongs inside the scoped query so DISTINCT applies per owner.
func AssociationCount[T, R any](q Select[R], source string, parent, foreign []string) Expr[T, int64] {
	return Expr[T, int64]{write: assocCountNode(q.core, source, parent, foreign, false)}
}

// ReferencedCount correlates a through query whose outer row holds the
// foreign key. SQLite must compare using the intermediate parent's rules.
func ReferencedCount[T, R any](q Select[R], source string, foreign, parent []string) Expr[T, int64] {
	return Expr[T, int64]{write: assocCountNode(q.core, source, foreign, parent, true)}
}

//go:noinline
func invalidPredCore(err error) predCore {
	return predCore{write: func(c *compiler, _ string) {
		if err == nil {
			c.err = fmt.Errorf("arel: invalid predicate")
		} else {
			c.err = err
		}
	}}
}

// InvalidPredicate propagates a scope construction error to statement compilation.
func InvalidPredicate[T any](err error) Predicate[T] {
	return Predicate[T]{core: invalidPredCore(err)}
}

//go:noinline
func keyMembershipPred(columns []node, inner selectCore) predCore {
	return predCore{write: func(c *compiler, s string) {
		c.WriteByte('(')
		c.list(s, columns, ", ")
		c.WriteString(") IN (")
		inner.appendSQL(c)
		c.WriteByte(')')
	}}
}

func inKeyQueryPred(fields []node, q selectCore) predCore {
	if !q.validBounds() {
		return invalidPredCore(fmt.Errorf("arel: negative key query bound"))
	}
	if q.limit == nil && q.offset == nil && len(q.distinctOn) == 0 {
		q.omitOrder = true
	}
	inner := selectCore{alias: "_grail_excluded", derived: q.appendSQL}
	for _, field := range fields {
		if field == nil {
			return invalidPredCore(fmt.Errorf("arel: missing key column"))
		}
		inner.filters = append(inner.filters, predCore{write: comparison(field, " IS NOT NULL", nil)})
	}
	inner.projects = fields
	return keyMembershipPred(fields, inner)
}

// InKeyQuery compares a complete key against a result set. The derived table
// keeps the inner query's page and DISTINCT ON selection intact. Skip NULL
// identities so negating this predicate cannot poison every comparison.
func InKeyQuery[T any](fields []Expr[T, any], src Source[T]) Predicate[T] {
	if len(fields) == 0 || src == nil {
		return InvalidPredicate[T](fmt.Errorf("arel: missing key or source"))
	}
	cols := make([]node, len(fields))
	for i, field := range fields {
		cols[i] = field.write
	}
	return Predicate[T]{core: inKeyQueryPred(cols, requiredSource(src).core)}
}
