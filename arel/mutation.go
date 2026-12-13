package arel

import (
	"errors"
	"fmt"
	"slices"
)

// Target identifies a column in an INSERT list or conflict target.
type Target[T any] interface{ target(*T) string }

func (col Column[T, V]) target(*T) string { return string(col) }
func (col Column[T, V]) SetExpr(v Value[T, V]) Assignment[T] {
	var write node
	if v != nil {
		write = v.Expr().write
	}
	if write == nil {
		write = func(c *compiler, _ string) { c.err = errors.New("arel: missing assignment expression") }
	}
	return Assignment[T]{name: string(col), expression: write}
}
func (col Column[T, V]) Excluded() Expr[T, V] { return Ref[T]("excluded", col) }
func (col Column[T, V]) Default() Assignment[T] {
	return Assignment[T]{name: string(col), expression: func(c *compiler, _ string) { c.postgresOnly("per-column DEFAULT"); c.WriteString("DEFAULT") }}
}

func (a Assignment[T]) appendSQL(c *compiler, s string) {
	if a.expression != nil {
		a.expression(c, s)
	} else {
		c.bind(a.value)
	}
}

type changes[T any] []Assignment[T]

func (fields changes[T]) names() ([]string, error) {
	seen := map[string]bool{}
	names := make([]string, len(fields))
	for i, f := range fields {
		if f.name == "" || seen[f.name] {
			return nil, fmt.Errorf("invalid or duplicate assignment %q", f.name)
		}
		seen[f.name] = true
		names[i] = f.name
	}
	return names, nil
}

func (fields changes[T]) set(c *compiler, s string) error {
	if len(fields) == 0 {
		return errors.New("empty SET list")
	}
	if _, err := fields.names(); err != nil {
		return err
	}
	c.WriteString(" SET ")
	for i, f := range fields {
		if i > 0 {
			c.WriteString(", ")
		}
		c.ident(f.name)
		c.WriteString(" = ")
		f.appendSQL(c, s)
	}
	return nil
}

func (c *compiler) names(names []string) {
	c.WriteString(" (")
	for i, name := range names {
		if i > 0 {
			c.WriteString(", ")
		}
		c.ident(name)
	}
	c.WriteByte(')')
}

// Mutation compiles INSERT, UPDATE and DELETE. Build validates the shape before
// returning SQL. UPDATE and DELETE require Where or an explicit AllRows.
type Mutation[T any] struct {
	kind         string
	table        source
	ctes         []CTE
	recursive    bool
	constraint   *string
	indexSQL     *string
	indexDialect Dialect
	indexWhere   []Predicate[T]
	rows         []changes[T]
	defaults     bool
	source       *CTE
	columns      []string
	conflict     bool
	keys         []string
	assignments  changes[T]
	filters      []Predicate[T]
	all          bool
	returning    bool
	output       []node
}

func Insert[T any](schema, table string) Mutation[T] {
	return Mutation[T]{kind: "INSERT INTO", table: source{schema: schema, name: table}}
}
func Update[T any](schema, table string) Mutation[T] {
	return Mutation[T]{kind: "UPDATE", table: source{schema: schema, name: table}}
}
func Delete[T any](schema, table string) Mutation[T] {
	return Mutation[T]{kind: "DELETE FROM", table: source{schema: schema, name: table}}
}

func (m Mutation[T]) With(ctes ...CTE) Mutation[T] {
	m.ctes = append(slices.Clip(m.ctes), ctes...)
	return m
}
func (m Mutation[T]) WithRecursive(ctes ...CTE) Mutation[T] {
	m.recursive = true
	return m.With(ctes...)
}

func (m Mutation[T]) Values(fields ...Assignment[T]) Mutation[T] {
	return m.Rows(fields)
}

// Rows appends a batch in one allocation for the outer list.
func (m Mutation[T]) Rows(batch ...[]Assignment[T]) Mutation[T] {
	m.rows = slices.Grow(slices.Clip(m.rows), len(batch))
	for _, row := range batch {
		m.rows = append(m.rows, slices.Clone(row))
	}
	return m
}
func (m Mutation[T]) DefaultValues() Mutation[T] { m.defaults = true; return m }

func targetNames[T any](cols []Target[T]) []string {
	names := make([]string, len(cols))
	for i, col := range cols {
		names[i] = col.target(nil)
	}
	return names
}

// InsertFrom accepts a typed source, including a generated relation.
func InsertFrom[T, R any](m Mutation[T], src Source[R], cols ...Target[T]) Mutation[T] {
	return m.FromSelect(src.Query(), cols...)
}

// SelectStatement is a SELECT that can share the enclosing bind sequence.
type SelectStatement interface{ appendSQL(*compiler) }

// FromSelect uses a SELECT as the inserted rows, ordered like the supplied columns.
func (m Mutation[T]) FromSelect(q SelectStatement, cols ...Target[T]) Mutation[T] {
	m.source = &CTE{write: q.appendSQL}
	m.columns = targetNames(cols)
	return m
}

// From supplies an aliased source for UPDATE FROM or DELETE USING.
func (m Mutation[T]) From(src CTE) Mutation[T] { m.source = &src; return m }

// OnConflict does nothing on conflict unless Set supplies the update list.
func (m Mutation[T]) OnConflict(cols ...Target[T]) Mutation[T] {
	m.conflict = true
	m.keys = targetNames(cols)
	m.constraint = nil
	m.indexSQL = nil
	m.indexWhere = nil
	return m
}

// OnConflictSQL uses the native inference clause of a trusted catalog index,
// including the key list in parentheses and any WHERE predicate. Never pass
// application input or a bare index name here.
func (m Mutation[T]) OnConflictSQL(dialect Dialect, target string) Mutation[T] {
	m = m.OnConflict()
	m.indexSQL = &target
	m.indexDialect = dialect
	return m
}

// ConflictWhere is the partial index predicate, separate from DO UPDATE WHERE.
func (m Mutation[T]) ConflictWhere(p ...Predicate[T]) Mutation[T] {
	m.indexWhere = append(slices.Clip(m.indexWhere), p...)
	return m
}

func (m Mutation[T]) OnConstraint(name string) Mutation[T] {
	m = m.OnConflict()
	m.constraint = &name
	return m
}

func (m Mutation[T]) Set(fields ...Assignment[T]) Mutation[T] {
	m.assignments = append(slices.Clip(m.assignments), fields...)
	return m
}
func (m Mutation[T]) Where(p ...Predicate[T]) Mutation[T] {
	m.filters = append(slices.Clip(m.filters), p...)
	return m
}
func (m Mutation[T]) AllRows() Mutation[T] { m.all = true; return m }
func (m Mutation[T]) Returning(items ...Term[T]) Mutation[T] {
	m.returning = true
	m.output = nodes(items)
	return m
}

func (m Mutation[T]) insert(c *compiler) error {
	if m.all {
		return errors.New("AllRows is invalid on INSERT")
	}
	switch {
	case m.defaults:
		if len(m.rows) > 0 || m.source != nil {
			return errors.New("DEFAULT VALUES cannot be combined with another source")
		}
		if m.conflict && c.dialect == SQLite {
			return errors.New("SQLite does not support ON CONFLICT after DEFAULT VALUES")
		}
		c.WriteString(" DEFAULT VALUES")
	case m.source != nil:
		if m.source.name != "" || len(m.rows) > 0 || len(m.columns) == 0 {
			return errors.New("INSERT FROM SELECT requires target columns and no VALUES")
		}
		seen := map[string]bool{}
		for _, col := range m.columns {
			if col == "" || seen[col] {
				return fmt.Errorf("invalid or duplicate insert column %q", col)
			}
			seen[col] = true
		}
		c.names(m.columns)
		c.WriteByte(' ')
		if m.conflict && c.dialect == SQLite {
			// Disambiguate ON CONFLICT from JOIN ... ON for arbitrary SELECTs.
			c.WriteString("SELECT * FROM (")
			m.source.write(c)
			c.WriteString(") WHERE 1")
		} else {
			m.source.write(c)
		}
	case len(m.rows) > 0:
		var names []string
		for i, row := range m.rows {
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
				c.WriteString(" VALUES ")
			} else {
				if !slices.Equal(names, cols) {
					return errors.New("INSERT rows must have the same columns in the same order")
				}
				c.WriteString(", ")
			}
			c.WriteByte('(')
			for j, v := range row {
				if j != 0 {
					c.WriteString(", ")
				}
				v.appendSQL(c, m.table.name)
			}
			c.WriteByte(')')
		}
	default:
		return errors.New("INSERT needs rows, SELECT or DEFAULT VALUES")
	}
	return m.appendConflict(c)
}

func (m Mutation[T]) appendConflict(c *compiler) error {
	if len(m.indexWhere) > 0 && (!m.conflict || len(m.keys) == 0) {
		return errors.New("partial conflict predicate needs target columns")
	}
	if !m.conflict {
		if len(m.assignments) > 0 || len(m.filters) > 0 {
			return errors.New("INSERT SET or WHERE requires ON CONFLICT")
		}
		return nil
	}
	c.WriteString(" ON CONFLICT")
	switch {
	case m.constraint != nil:
		if *m.constraint == "" {
			return errors.New("empty conflict constraint")
		}
		c.postgresOnly("ON CONSTRAINT")
		c.WriteString(" ON CONSTRAINT ")
		c.ident(*m.constraint)
	case m.indexSQL != nil:
		if m.indexDialect != c.dialect {
			return errors.New("conflict index belongs to a different dialect")
		}
		if len(*m.indexSQL) < 3 || (*m.indexSQL)[0] != '(' {
			return errors.New("expected a catalog conflict target")
		}
		c.WriteByte(' ')
		c.WriteString(*m.indexSQL)
	case len(m.keys) > 0:
		for i, key := range m.keys {
			if key == "" || slices.Contains(m.keys[:i], key) {
				return fmt.Errorf("invalid conflict column %q", key)
			}
		}
		c.names(m.keys)
		conditions(c, "", " WHERE ", m.indexWhere)
	}
	if len(m.assignments) == 0 {
		if len(m.filters) != 0 {
			return errors.New("DO NOTHING cannot have a WHERE clause")
		}
		c.WriteString(" DO NOTHING")
		return nil
	}
	if len(m.keys) == 0 && m.constraint == nil && m.indexSQL == nil {
		return errors.New("ON CONFLICT DO UPDATE needs a conflict target")
	}
	c.WriteString(" DO UPDATE")
	return m.assignments.set(c, m.table.name)
}

func (m Mutation[T]) modify(c *compiler) error {
	if len(m.rows) != 0 || m.defaults || m.conflict || len(m.indexWhere) > 0 {
		return errors.New("INSERT clause on UPDATE or DELETE")
	}
	if len(m.filters) == 0 && !m.all {
		return errors.New("missing WHERE clause: use AllRows for an unfiltered mutation")
	}
	if m.kind == "UPDATE" {
		if err := m.assignments.set(c, m.table.name); err != nil {
			return err
		}
	} else if len(m.assignments) > 0 {
		return errors.New("SET on DELETE")
	}
	if m.source == nil {
		return nil
	}
	if m.source.name == "" {
		return errors.New("expected a named FROM source")
	}
	if m.kind == "UPDATE" {
		c.WriteString(" FROM (")
	} else {
		c.postgresOnly("DELETE USING")
		c.WriteString(" USING (")
	}
	m.source.write(c)
	c.WriteString(") AS ")
	c.ident(m.source.name)
	return nil
}

func (m Mutation[T]) Build() (string, []any, error) { return m.BuildFor(PostgreSQL) }

func (m Mutation[T]) BuildFor(d Dialect) (string, []any, error) {
	c := compiler{dialect: d}
	c.with(m.ctes, m.recursive)
	c.WriteString(m.kind)
	c.WriteByte(' ')
	c.qualified(m.table.schema, m.table.name)
	var err error
	switch m.kind {
	case "INSERT INTO":
		err = m.insert(&c)
	case "UPDATE", "DELETE FROM":
		err = m.modify(&c)
	default:
		err = errors.New("uninitialized mutation")
	}
	if err != nil {
		return "", nil, err
	}
	conditions(&c, m.table.name, " WHERE ", m.filters)
	if !m.returning {
		return c.result()
	}
	c.WriteString(" RETURNING ")
	if len(m.output) > 0 {
		source := m.table.name
		if d == SQLite {
			source = ""
		}
		c.list(source, m.output, ", ")
		return c.result()
	}
	if d == SQLite {
		c.WriteByte('*')
		return c.result()
	}
	c.ident(m.table.name)
	c.WriteString(".*")
	return c.result()
}

// Statement is the common execution boundary for reads and writes.
type Statement interface{ Build() (string, []any, error) }

func (q Select[T]) Build() (string, []any, error) { return q.BuildFor(PostgreSQL) }

func (q Select[T]) BuildFor(d Dialect) (string, []any, error) {
	c := compiler{dialect: d}
	q.appendSQL(&c)
	return c.result()
}
