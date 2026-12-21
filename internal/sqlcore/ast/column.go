package ast

import "errors"

type AssignCore struct {
	Value      any
	Expression Node
	Name       string
}

type PredCore struct {
	Write Node
	// Creation uses only conjunctive literal equalities.
	eachEquality func(func(AssignCore)) bool
	partial      Node
	// A grouped write can recheck comparisons on the target row after a
	// lock wait. A mixed AND can still contribute some of its conjuncts.
	Local bool
}

//go:noinline
func (p PredCore) Combine(op string, right PredCore) PredCore {
	return PredCore{Write: combineNode(p.Write, op, right.Write), Local: p.Local && right.Local}
}

//go:noinline
func combineNode(left Node, op string, right Node) Node {
	return func(c *Compiler, s string) {
		c.writeByte('(')
		left.render(c, s)
		c.writeString(op)
		right.render(c, s)
		c.writeByte(')')
	}
}

func (p PredCore) And(right PredCore) PredCore {
	both := p.Combine(" AND ", right)
	if !both.Local {
		a, b := p.rowFilter(), right.rowFilter()
		switch {
		case a == nil:
			both.partial = b
		case b == nil:
			both.partial = a
		default:
			both.partial = combineNode(a, " AND ", b)
		}
	}
	// Compose visitors so chaining AND never copies a growing list of fields.
	left, next := p.eachEquality, right.eachEquality
	if left != nil || next != nil {
		both.eachEquality = func(yield func(AssignCore)) bool {
			a := left != nil && left(yield)
			b := next != nil && next(yield)
			return a && b
		}
	}
	return both
}

//go:noinline
func (p PredCore) Not() PredCore {
	return PredCore{Write: notNode(p.Write), Local: p.Local}
}

//go:noinline
func notNode(inner Node) Node {
	return func(c *Compiler, s string) {
		c.writeString("NOT (")
		inner.render(c, s)
		c.writeByte(')')
	}
}

//go:noinline
func (p PredCore) WithEquality(a AssignCore) PredCore {
	p.Local = true
	p.eachEquality = func(yield func(AssignCore)) bool { yield(a); return true }
	return p
}

func (p PredCore) rowFilter() Node {
	if p.Local {
		return p.Write
	}
	return p.partial
}

//go:noinline
func ColumnNode(name string) Node {
	return func(c *Compiler, s string) { c.qualified(s, name) }
}

func InParamsPred(left Node, negated bool, params []Node) PredCore {
	if len(params) == 0 {
		return PredCore{Write: emptyMembership(left, negated)}
	}
	op := " IN "
	if negated {
		op = " NOT IN "
	}
	return PredCore{Write: Comparison(left, op, listNode(params))}
}

//go:noinline
func listNode(params []Node) Node {
	return func(c *Compiler, s string) {
		c.writeByte('(')
		c.list(s, params, ", ")
		c.writeByte(')')
	}
}

//go:noinline
func InQueryPred(left Node, p ProjectedQuery) PredCore {
	return PredCore{Write: Comparison(left, " IN (", func(c *Compiler, _ string) {
		p.write(c)
		c.writeByte(')')
	})}
}

//go:noinline
func BetweenPred(left, a, b Node) PredCore {
	return PredCore{Write: Comparison(left, " BETWEEN ", func(c *Compiler, s string) {
		a(c, s)
		c.writeString(" AND ")
		b(c, s)
	})}
}

//go:noinline
func AnyPred(left, right Node) PredCore {
	return PredCore{Write: func(c *Compiler, s string) {
		c.postgresOnly("ANY")
		left.render(c, s)
		c.writeString(" = ANY (")
		right.render(c, s)
		c.writeByte(')')
	}}
}

type OrderCore struct {
	Write      Node
	Dir, Nulls string
	Column     string
}

// Validate even discarded operands. An invalid NOT IN must never widen a
// write to WHERE TRUE. Keep discarded bind slots out of the real statement.
//
//go:noinline
func emptyMembership(left Node, negated bool) Node {
	return func(c *Compiler, source string) {
		probe := Compiler{dialect: c.dialect}
		left.render(&probe, source)
		if probe.err != nil {
			c.err = probe.err
			return
		}
		if negated {
			c.writeString("TRUE")
		} else {
			c.writeString("FALSE")
		}
	}
}

func MissingAssignNode(c *Compiler, _ string) {
	c.err = errors.New("arel: missing assignment expression")
}

func DefaultAssignNode(c *Compiler, _ string) {
	c.postgresOnly("per-column DEFAULT")
	c.writeString("DEFAULT")
}
