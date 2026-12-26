package ast

import "strconv"

type JoinCore struct {
	Kind       string
	alias      string
	source     Node
	Conditions []PredCore
	parent     bool
}

func (q SelectCore) joinsAlias(d Dialect, name string) bool {
	for _, j := range q.Joins {
		if d.sameAlias(name, j.alias) {
			return true
		}
	}
	return false
}

// Keep generated names local to the SELECT. A derived table exposes its
// alias here, while its internal joins belong to a separate scope.
func (q SelectCore) freeAlias(d Dialect, base, reserved string) string {
	name := base
	// Only the table, the reserved name and each existing join can collide.
	for n := 1; n <= len(q.Joins)+2; n++ {
		if !d.sameAlias(name, q.Qualifier()) && !d.sameAlias(name, reserved) && !q.joinsAlias(d, name) {
			break
		}
		name = base + "_"
		if n > 1 {
			name += strconv.Itoa(n)
		}
	}
	return name
}

func (j JoinCore) write(c *Compiler, s string) {
	c.writeString(j.Kind)
	j.source.render(c, j.alias)
	if len(j.Conditions) == 0 {
		c.writeString(" ON ")
		c.truth(true)
		return
	}
	conditions(c, s, " ON ", j.Conditions)
}

// Only a bare source can lose its SELECT without changing the result.
//
//go:noinline
func (q SelectCore) bareTable() bool {
	return q.Derived == nil && !q.From.Function && !q.Distinct && q.Lock == "" && q.wait == "" &&
		q.Limit == nil && q.Offset == nil && len(q.Filters)+len(q.Projects)+len(q.Group)+len(q.Having)+len(q.Order)+len(q.Joins)+len(q.DistinctOn) == 0
}

//go:noinline
func JoinOnCore(q SelectCore, alias string, ps []PredCore) JoinCore {
	return JoinCore{Kind: " JOIN ", Conditions: ps, alias: alias, source: func(c *Compiler, alias string) {
		if c.dialect == SQLite && q.bareTable() {
			q.From.appendSQL(c)
			c.writeString(" AS ")
			c.ident(alias)
			return
		}
		c.writeByte('(')
		q.AppendSQL(c)
		c.writeString(") AS ")
		c.ident(alias)
	}}
}

//go:noinline
func OrderFromCore(alias string, o OrderCore) OrderCore {
	return OrderCore{Write: func(c *Compiler, _ string) { o.Write.render(c, alias) }, Dir: o.Dir, Nulls: o.Nulls}
}
