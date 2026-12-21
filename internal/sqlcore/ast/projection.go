package ast

import "errors"

type ProjectedQuery struct {
	render     func(*Compiler, bool)
	EmptyInput bool
}

//go:noinline
func ProjectedCore(q SelectCore) ProjectedQuery {
	return ProjectedQuery{EmptyInput: q.EmptyPage(), render: func(c *Compiler, first bool) {
		if first {
			q.FirstQuery().AppendSQL(c)
		} else {
			q.AppendSQL(c)
		}
	}}
}

func (p ProjectedQuery) appendTo(c *Compiler, first bool) {
	if p.render == nil {
		if c.err == nil {
			c.err = errors.New("arel: invalid projection")
		}
		return
	}
	p.render(c, first)
}

func (p ProjectedQuery) write(c *Compiler) { p.appendTo(c, false) }

func (p ProjectedQuery) Build() (string, []any, error) { return p.BuildFor(PostgreSQL) }

func (p ProjectedQuery) BuildFor(d Dialect) (string, []any, error) {
	c := Compiler{dialect: d}
	p.write(&c)
	return c.result()
}

// BuildFirstFor caps the query at one row, preserving LIMIT 0 and the existing order.
func (p ProjectedQuery) BuildFirstFor(d Dialect) (string, []any, error) {
	c := Compiler{dialect: d}
	p.appendTo(&c, true)
	return c.result()
}

//go:noinline
func SelectColumnFrom(q SelectCore, write Node) ProjectedQuery {
	if write == nil {
		return ProjectedQuery{}
	}
	q.Projects = []Node{write}
	return ProjectedCore(q)
}
