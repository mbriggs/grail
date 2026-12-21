package ast

import (
	"fmt"
	"slices"
	"strconv"
)

// Equal compares the declared SQL type and the supplied Go value for
// key deduplication. Floating NaNs match. No database collation is applied.
func (a Argument) Equal(b Argument) bool {
	return a.schema == b.schema && a.name == b.name && keyEqual(a.value, b.value)
}

// HashArguments groups potential matches for Argument.Equal.
// Collisions, including equal values with different SQL types, are resolved by Equal.
func HashArguments[A handle[Argument]](args []A) uint64 {
	return keyHashBy(args, func(a A) any { return Read(a).value })
}

func (a Argument) appendSQL(c *Compiler) {
	c.bind(a.value)
	a.cast(c)
}

func (a *Argument) bindOnce(c *Compiler) {
	c.bindOnce(&a.value)
	a.cast(c)
}

func (a Argument) cast(c *Compiler) {
	if c.dialect == SQLite {
		return
	}
	c.writeString("::")
	c.qualified(a.schema, a.name)
}

//go:noinline
func KeyNode(src, name string) Node {
	if src != "" {
		return RefNode(src, name)
	}
	return ColumnNode(name)
}

func WhereAssociationKey[A handle[Argument]](q SelectCore, src string, columns []string, key []A, foreign []string) SelectCore {
	if len(key) == 0 || len(key) != len(columns) || foreign != nil && len(foreign) != len(key) {
		q.incompleteKey = true
		q.Filters = append(slices.Clip(q.Filters), PredCore{Write: falseNode})
		return q
	}
	filters := slices.Clip(q.Filters)
	for i, col := range columns {
		arg := Read(key[i])
		p := PredCore{Write: Comparison(KeyNode(src, col), " = ", KeyValueNode(arg))}
		if foreign != nil {
			a := AssignCore{Name: foreign[i], Value: arg.value}
			if src == "" {
				p = p.WithEquality(a)
			} else {
				p.eachEquality = func(yield func(AssignCore)) bool { yield(a); return true }
			}
		}
		filters = append(filters, p)
	}
	q.Filters = filters
	return q
}

func (q SelectCore) KeyPage(size int) (query SelectCore, start, count int, err error) {
	if !q.ValidBounds() || size < 0 {
		return q, 0, 0, fmt.Errorf("arel: negative key page bound")
	}
	if q.Offset != nil {
		start = min(*q.Offset, size)
	}
	count = size - start
	if q.Limit != nil {
		count = min(count, *q.Limit)
	}
	if len(q.Order) > 0 {
		return q, 0, count, nil
	}
	q.Offset, q.Limit = nil, nil
	return q, start, count, nil
}

func (q SelectCore) groupsBy(columns []string) bool {
	for _, name := range columns {
		if name == "" || !slices.ContainsFunc(q.Group, func(term GroupTerm) bool { return term.Column == name }) {
			return false
		}
	}
	return true
}

func MatchKeysFor[A handle[Argument]](q SelectCore, d Dialect, src string, columns []string, keys [][]A, collations ...string) (string, []any, error) {
	if err := validateKeyBatch(columns, keys); err != nil {
		return "", nil, err
	}
	alias := q.freeAlias(d, "_grail_keys", src)
	position := "n"
	if d == SQLite {
		position = "column1"
	}
	project := q.Projects
	if len(project) == 0 {
		project = []Node{(*Compiler).AllColumns}
	}
	slot := RefNode(alias, position)
	q.Projects = append([]Node{slot}, project...)
	// Distinct requests can match one key under database equality.
	// Group them separately so the VALUES join cannot inflate aggregates.
	// SQLite also permits grouping across keys. Keep those groups intact.
	if len(q.Group) > 0 && (d == PostgreSQL || src == "" && q.groupsBy(columns)) {
		q.Group = append(slices.Clip(q.Group), GroupTerm{Write: slot})
	}
	j := JoinCore{Kind: " JOIN ", alias: alias, source: func(c *Compiler, alias string) {
		c.writeString("(VALUES ")
		for i, key := range keys {
			if i > 0 {
				c.writeString(", ")
			}
			c.writeByte('(')
			c.writeString(strconv.Itoa(i))
			for _, arg := range key {
				c.writeString(", ")
				Read(arg).appendSQL(c)
			}
			c.writeByte(')')
		}
		c.writeString(") AS ")
		c.ident(alias)
		if d == SQLite {
			return
		}
		c.writeString("(n")
		for i := range columns {
			c.writeString(", k" + strconv.Itoa(i))
		}
		c.writeByte(')')
	}}
	for i, col := range columns {
		left := KeyNode(src, col)
		if i < len(collations) && collations[i] != "" {
			left = SqliteCollateNode(left, collations[i])
		}
		name := "k" + strconv.Itoa(i)
		if d == SQLite {
			name = "column" + strconv.Itoa(i+2)
		}
		j.Conditions = append(j.Conditions, PredCore{Write: Comparison(left, " = ", RefNode(alias, name))})
	}
	q.Joins = append(slices.Clip(q.Joins), j)
	return q.BuildFor(d)
}

//go:noinline
func KeyValueNode(arg Argument) Node {
	return func(c *Compiler, _ string) { arg.bindOnce(c) }
}

func InTuplesPred(fields []Node, keys [][]any) PredCore {
	if len(fields) == 0 {
		return InvalidPredCore(fmt.Errorf("arel: missing tuple columns"))
	}
	for i, col := range fields {
		if col == nil {
			return InvalidPredCore(fmt.Errorf("arel: invalid tuple column %d", i+1))
		}
	}
	if len(keys) == 0 {
		return PredCore{Write: falseNode}
	}
	var params []any
	for _, key := range keys {
		if len(key) != len(fields) {
			return InvalidPredCore(fmt.Errorf("arel: expected %d tuple fields, got %d", len(fields), len(key)))
		}
		params = append(params, key...)
	}
	if len(fields) == 1 {
		pnodes := make([]Node, len(params))
		for i, v := range params {
			pnodes[i] = Value(v)
		}
		return InParamsPred(fields[0], false, pnodes)
	}
	return PredCore{Write: func(c *Compiler, s string) {
		c.writeByte('(')
		for i, field := range fields {
			if i > 0 {
				c.writeString(", ")
			}
			field(c, s)
		}
		c.writeString(") IN (")
		if c.dialect == SQLite {
			c.writeString("VALUES ")
		}
		for i := 0; i < len(params); i += len(fields) {
			if i != 0 {
				c.writeString(", ")
			}
			c.writeByte('(')
			for j := range fields {
				if j != 0 {
					c.writeString(", ")
				}
				c.bind(params[i+j])
			}
			c.writeByte(')')
		}
		c.writeByte(')')
	}}
}

//go:noinline
func AssocCountNode(q SelectCore, src string, owner, related []string, forward bool) Node {
	owner, related = slices.Clone(owner), slices.Clone(related)
	return func(c *Compiler, outer string) {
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
		if c.dialect.sameAlias(child.Qualifier(), outer) {
			child.Alias = q.freeAlias(c.dialect, "_grail_child", src)
		}
		filters := slices.Clip(child.Filters)
		for i, key := range owner {
			parent, referencing := KeyNode(outer, key), KeyNode(src, related[i])
			if forward {
				parent, referencing = referencing, parent
			}
			filters = append(filters, FkEqualPred(parent, referencing))
		}
		child.Filters = filters
		c.writeByte('(')
		child.appendCount(c)
		c.writeByte(')')
	}
}

//go:noinline
func InvalidPredCore(err error) PredCore {
	return PredCore{Write: func(c *Compiler, _ string) {
		if err == nil {
			c.err = fmt.Errorf("arel: invalid predicate")
		} else {
			c.err = err
		}
	}}
}

//go:noinline
func keyMembershipPred(columns []Node, inner SelectCore) PredCore {
	return PredCore{Write: func(c *Compiler, s string) {
		c.writeByte('(')
		c.list(s, columns, ", ")
		c.writeString(") IN (")
		inner.AppendSQL(c)
		c.writeByte(')')
	}}
}

func InKeyQueryPred(fields []Node, q SelectCore) PredCore {
	if !q.ValidBounds() {
		return InvalidPredCore(fmt.Errorf("arel: negative key query bound"))
	}
	if q.Limit == nil && q.Offset == nil && len(q.DistinctOn) == 0 {
		q.omitOrder = true
	}
	inner := SelectCore{Alias: "_grail_excluded", Derived: q.AppendSQL}
	for _, field := range fields {
		if field == nil {
			return InvalidPredCore(fmt.Errorf("arel: missing key column"))
		}
		inner.Filters = append(inner.Filters, PredCore{Write: Comparison(field, " IS NOT NULL", nil)})
	}
	inner.Projects = fields
	return keyMembershipPred(fields, inner)
}

func validateKeyBatch[A any](columns []string, keys [][]A) error {
	if len(keys) == 0 || len(columns) == 0 {
		return fmt.Errorf("empty key batch")
	}
	for _, key := range keys {
		if len(key) != len(columns) {
			return fmt.Errorf("expected %d key parts, got %d", len(columns), len(key))
		}
	}
	return nil
}
