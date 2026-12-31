package ast

import (
	"errors"
	"fmt"
	"slices"
)

func (a AssignCore) appendSQL(c *Compiler, s string) {
	if a.Expression != nil {
		a.Expression(c, s)
	} else {
		c.bind(a.Value)
	}
}

type assignList []AssignCore

func (fields assignList) names() ([]string, error) {
	seen := map[string]bool{}
	names := make([]string, len(fields))
	for i, f := range fields {
		if f.Name == "" || seen[f.Name] {
			return nil, fmt.Errorf("invalid or duplicate assignment %q", f.Name)
		}
		seen[f.Name] = true
		names[i] = f.Name
	}
	return names, nil
}

func (fields assignList) set(c *Compiler, s string) error {
	if len(fields) == 0 {
		return errors.New("empty SET list")
	}
	if _, err := fields.names(); err != nil {
		return err
	}
	c.writeString(" SET ")
	for i, f := range fields {
		if i > 0 {
			c.writeString(", ")
		}
		c.ident(f.Name)
		c.writeString(" = ")
		f.appendSQL(c, s)
	}
	return nil
}

func (c *Compiler) names(names []string) {
	c.writeString(" (")
	for i, name := range names {
		if i > 0 {
			c.writeString(", ")
		}
		c.ident(name)
	}
	c.writeByte(')')
}

type MutationCore struct {
	Constraint   *string
	IndexSQL     *string
	Kind         string
	Rows         []assignList
	Output       []Node
	IndexWhere   []PredCore
	Filters      []PredCore
	Assignments  assignList
	keys         []string
	Table        Source
	conflict     bool
	Defaults     bool
	All          bool
	Returning    bool
	IndexDialect Dialect
}

//go:noinline
func (m MutationCore) OnConflict(keys []string) MutationCore {
	m.conflict = true
	m.keys = keys
	m.Constraint = nil
	m.IndexSQL = nil
	m.IndexWhere = nil
	return m
}

func (m MutationCore) insert(c *Compiler) error {
	if m.All {
		return errors.New("AllRows is invalid on INSERT")
	}
	switch {
	case m.Defaults:
		if len(m.Rows) > 0 {
			return errors.New("DEFAULT VALUES cannot be combined with another source")
		}
		if m.conflict && c.dialect == SQLite {
			return errors.New("SQLite does not support ON CONFLICT after DEFAULT VALUES")
		}
		c.writeString(" DEFAULT VALUES")
	case len(m.Rows) > 0:
		if err := m.insertValues(c); err != nil {
			return err
		}
	default:
		return errors.New("INSERT needs rows or DEFAULT VALUES")
	}
	return m.appendConflict(c)
}

func (m MutationCore) appendConflict(c *Compiler) error {
	if len(m.IndexWhere) > 0 && (!m.conflict || len(m.keys) == 0) {
		return errors.New("partial conflict predicate needs target columns")
	}
	if !m.conflict {
		if len(m.Assignments) > 0 || len(m.Filters) > 0 {
			return errors.New("INSERT SET or WHERE requires ON CONFLICT")
		}
		return nil
	}
	if err := m.conflictTarget(c); err != nil {
		return err
	}
	if len(m.Assignments) == 0 {
		if len(m.Filters) != 0 {
			return errors.New("DO NOTHING cannot have a WHERE clause")
		}
		c.writeString(" DO NOTHING")
		return nil
	}
	if len(m.keys) == 0 && m.Constraint == nil && m.IndexSQL == nil {
		return errors.New("ON CONFLICT DO UPDATE needs a conflict target")
	}
	c.writeString(" DO UPDATE")
	return m.Assignments.set(c, m.Table.Name)
}

func (m MutationCore) modify(c *Compiler) error {
	if len(m.Rows) != 0 || m.Defaults || m.conflict || len(m.IndexWhere) > 0 {
		return errors.New("INSERT clause on UPDATE or DELETE")
	}
	if len(m.Filters) == 0 && !m.All {
		return errors.New("missing WHERE clause: use AllRows for an unfiltered mutation")
	}
	if m.Kind == "UPDATE" {
		if err := m.Assignments.set(c, m.Table.Name); err != nil {
			return err
		}
	} else if len(m.Assignments) > 0 {
		return errors.New("SET on DELETE")
	}
	return nil
}

func (m MutationCore) BuildFor(d Dialect) (string, []any, error) {
	c := Compiler{dialect: d}
	m.appendMutation(&c)
	return c.result()
}

func (m MutationCore) appendMutation(c *Compiler) {
	c.writeString(m.Kind)
	c.writeByte(' ')
	c.qualified(m.Table.Schema, m.Table.Name)
	var err error
	switch m.Kind {
	case "INSERT INTO":
		err = m.insert(c)
	case "UPDATE", "DELETE FROM":
		err = m.modify(c)
	default:
		err = errors.New("uninitialized mutation")
	}
	if err != nil {
		c.err = err
		return
	}
	conditions(c, m.Table.Name, " WHERE ", m.Filters)
	if !m.Returning {
		return
	}
	c.writeString(" RETURNING ")
	source := m.Table.Name
	if c.dialect == SQLite {
		source = ""
	}
	if len(m.Output) > 0 {
		c.list(source, m.Output, ", ")
	} else {
		c.AllColumns(source)
	}
}

func (q SelectCore) BuildFor(d Dialect) (string, []any, error) {
	c := Compiler{dialect: d}
	q.AppendSQL(&c)
	return c.result()
}

func (m MutationCore) insertValues(c *Compiler) error {
	var names []string
	for i, row := range m.Rows {
		cols, err := row.names()
		if err != nil {
			return err
		}
		if len(cols) == 0 {
			return errors.New("empty INSERT row")
		}
		if i == 0 {
			names = cols
			c.names(names)
			c.writeString(" VALUES ")
		} else {
			if !slices.Equal(names, cols) {
				return errors.New("INSERT rows must have the same columns in the same order")
			}
			c.writeString(", ")
		}
		c.writeByte('(')
		for j, v := range row {
			if j != 0 {
				c.writeString(", ")
			}
			v.appendSQL(c, m.Table.Name)
		}
		c.writeByte(')')
	}
	return nil
}

func (m MutationCore) conflictTarget(c *Compiler) error {
	c.writeString(" ON CONFLICT")
	switch {
	case m.Constraint != nil:
		if *m.Constraint == "" {
			return errors.New("empty conflict constraint")
		}
		c.postgresOnly("ON CONSTRAINT")
		c.writeString(" ON CONSTRAINT ")
		c.ident(*m.Constraint)
	case m.IndexSQL != nil:
		if m.IndexDialect != c.dialect {
			return errors.New("conflict index belongs to a different dialect")
		}
		if len(*m.IndexSQL) < 3 || (*m.IndexSQL)[0] != '(' {
			return errors.New("expected a catalog conflict target")
		}
		c.writeByte(' ')
		c.writeString(*m.IndexSQL)
	case len(m.keys) > 0:
		for i, key := range m.keys {
			if key == "" || slices.Contains(m.keys[:i], key) {
				return fmt.Errorf("invalid conflict column %q", key)
			}
		}
		c.names(m.keys)
		// Both engines match a partial index by its text. A generic plan doesn't know a
		// parameter's value, so PostgreSQL would refuse the statement once it uses one.
		c.inline = true
		conditions(c, "", " WHERE ", m.IndexWhere)
		c.inline = false
	}
	return nil
}
