package arel

import (
	"errors"
	"fmt"
	"slices"

	"github.com/mbriggs/grail/internal/catalogsql"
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
		write = missingAssignNode
	}
	return Assignment[T]{core: assignCore{name: string(col), expression: write}}
}
func (col Column[T, V]) Excluded() Expr[T, V] {
	return Expr[T, V]{write: refNode("excluded", string(col))}
}
func (col Column[T, V]) Default() Assignment[T] {
	return Assignment[T]{core: assignCore{name: string(col), expression: defaultAssignNode}}
}

func (a assignCore) appendSQL(c *compiler, s string) {
	if a.expression != nil {
		a.expression(c, s)
	} else {
		c.bind(a.value)
	}
}

type assignList []assignCore

func (fields assignList) names() ([]string, error) {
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

func (fields assignList) set(c *compiler, s string) error {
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
		c.ident(f.name)
		c.writeString(" = ")
		f.appendSQL(c, s)
	}
	return nil
}

func (c *compiler) names(names []string) {
	c.writeString(" (")
	for i, name := range names {
		if i > 0 {
			c.writeString(", ")
		}
		c.ident(name)
	}
	c.writeByte(')')
}

type mutationCore struct {
	constraint   *string
	source       *CTE
	indexSQL     *string
	kind         string
	rows         []assignList
	columns      []string
	output       []node
	indexWhere   []predCore
	ctes         []CTE
	filters      []predCore
	assignments  assignList
	keys         []string
	table        source
	conflict     bool
	recursive    bool
	defaults     bool
	all          bool
	returning    bool
	indexDialect Dialect
}

// Mutation compiles INSERT, UPDATE and DELETE. Build validates the shape before
// returning SQL. UPDATE and DELETE require Where or an explicit AllRows.
type Mutation[T any] struct{ core mutationCore }

func Insert[T any](schema, table string) Mutation[T] {
	return Mutation[T]{core: mutationCore{kind: "INSERT INTO", table: source{schema: schema, name: table}}}
}
func Update[T any](schema, table string) Mutation[T] {
	return Mutation[T]{core: mutationCore{kind: "UPDATE", table: source{schema: schema, name: table}}}
}
func Delete[T any](schema, table string) Mutation[T] {
	return Mutation[T]{core: mutationCore{kind: "DELETE FROM", table: source{schema: schema, name: table}}}
}

func (m Mutation[T]) With(ctes ...CTE) Mutation[T] {
	m.core.ctes = append(slices.Clip(m.core.ctes), ctes...)
	return m
}
func (m Mutation[T]) WithRecursive(ctes ...CTE) Mutation[T] {
	m.core.recursive = true
	return m.With(ctes...)
}

func (m Mutation[T]) Values(fields ...Assignment[T]) Mutation[T] {
	return m.Rows(fields)
}

// Rows appends a batch in one allocation for the outer list.
func (m Mutation[T]) Rows(batch ...[]Assignment[T]) Mutation[T] {
	m.core.rows = slices.Grow(slices.Clip(m.core.rows), len(batch))
	for _, row := range batch {
		m.core.rows = append(m.core.rows, unwrapAssigns(row))
	}
	return m
}
func (m Mutation[T]) DefaultValues() Mutation[T] { m.core.defaults = true; return m }

func targetNames[T any](cols []Target[T]) []string {
	names := make([]string, len(cols))
	for i, col := range cols {
		if col != nil {
			names[i] = col.target(nil)
		}
	}
	return names
}

// InsertFrom accepts a typed source, including a generated relation.
func InsertFrom[T, R any](m Mutation[T], src Source[R], cols ...Target[T]) Mutation[T] {
	return m.FromSelect(requiredSource(src), cols...)
}

// SelectStatement is a SELECT that can share the enclosing bind sequence.
type SelectStatement interface{ appendSQL(*compiler) }

// FromSelect uses a SELECT as the inserted rows, ordered like the supplied columns.
func (m Mutation[T]) FromSelect(q SelectStatement, cols ...Target[T]) Mutation[T] {
	m.core.source = &CTE{write: missingSource}
	if q != nil {
		m.core.source.write = q.appendSQL
	}
	m.core.columns = targetNames(cols)
	return m
}

// From supplies an aliased source for UPDATE FROM or DELETE USING.
func (m Mutation[T]) From(src CTE) Mutation[T] { m.core.source = &src; return m }

//go:noinline
func (m mutationCore) onConflict(keys []string) mutationCore {
	m.conflict = true
	m.keys = keys
	m.constraint = nil
	m.indexSQL = nil
	m.indexWhere = nil
	return m
}

// OnConflict does nothing on conflict unless Set supplies the update list.
func (m Mutation[T]) OnConflict(cols ...Target[T]) Mutation[T] {
	m.core = m.core.onConflict(targetNames(cols))
	return m
}

// OnConflictSQL uses the native inference clause of a trusted catalog index,
// including the key list in parentheses and any WHERE predicate. Never pass
// application input or a bare index name here.
func (m Mutation[T]) OnConflictSQL(dialect Dialect, target catalogsql.Target) Mutation[T] {
	m.core = m.core.onConflict(nil)
	sql := target.SQL()
	m.core.indexSQL = &sql
	m.core.indexDialect = dialect
	return m
}

// ConflictWhere is the partial index predicate, separate from DO UPDATE WHERE.
func (m Mutation[T]) ConflictWhere(p ...Predicate[T]) Mutation[T] {
	m.core.indexWhere = append(slices.Clip(m.core.indexWhere), unwrapPreds(p)...)
	return m
}

func (m Mutation[T]) OnConstraint(name string) Mutation[T] {
	m.core = m.core.onConflict(nil)
	m.core.constraint = &name
	return m
}

func (m Mutation[T]) Set(fields ...Assignment[T]) Mutation[T] {
	m.core.assignments = append(slices.Clip(m.core.assignments), unwrapAssigns(fields)...)
	return m
}
func (m Mutation[T]) Where(p ...Predicate[T]) Mutation[T] {
	m.core.filters = append(slices.Clip(m.core.filters), unwrapPreds(p)...)
	return m
}
func (m Mutation[T]) AllRows() Mutation[T] { m.core.all = true; return m }
func (m Mutation[T]) Returning(items ...Term[T]) Mutation[T] {
	m.core.returning = true
	m.core.output = nodes(items)
	return m
}

func (m mutationCore) insert(c *compiler) error {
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
		c.writeString(" DEFAULT VALUES")
	case m.source != nil:
		if err := m.insertSelect(c); err != nil {
			return err
		}
	case len(m.rows) > 0:
		if err := m.insertValues(c); err != nil {
			return err
		}
	default:
		return errors.New("INSERT needs rows, SELECT or DEFAULT VALUES")
	}
	return m.appendConflict(c)
}

func (m mutationCore) appendConflict(c *compiler) error {
	if len(m.indexWhere) > 0 && (!m.conflict || len(m.keys) == 0) {
		return errors.New("partial conflict predicate needs target columns")
	}
	if !m.conflict {
		if len(m.assignments) > 0 || len(m.filters) > 0 {
			return errors.New("INSERT SET or WHERE requires ON CONFLICT")
		}
		return nil
	}
	if err := m.conflictTarget(c); err != nil {
		return err
	}
	if len(m.assignments) == 0 {
		if len(m.filters) != 0 {
			return errors.New("DO NOTHING cannot have a WHERE clause")
		}
		c.writeString(" DO NOTHING")
		return nil
	}
	if len(m.keys) == 0 && m.constraint == nil && m.indexSQL == nil {
		return errors.New("ON CONFLICT DO UPDATE needs a conflict target")
	}
	c.writeString(" DO UPDATE")
	return m.assignments.set(c, m.table.name)
}

func (m mutationCore) modify(c *compiler) error {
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
	return m.appendWriteSource(c)
}
func (m mutationCore) appendWriteSource(c *compiler) error {
	if m.source == nil {
		return nil
	}
	if m.source.mutates {
		return errors.New("data-changing CTE requires WITH")
	}
	if m.source.hint != "" {
		return errors.New("materialization requires WITH, not a derived FROM source")
	}
	if m.source.name == "" {
		return errors.New("expected a named FROM source")
	}
	if m.kind == "UPDATE" {
		c.writeString(" FROM (")
	} else {
		c.postgresOnly("DELETE USING")
		c.writeString(" USING (")
	}
	m.source.write(c)
	c.writeString(") AS ")
	c.ident(m.source.name)
	return nil
}

func (m Mutation[T]) Build() (string, []any, error)             { return m.core.buildFor(PostgreSQL) }
func (m Mutation[T]) BuildFor(d Dialect) (string, []any, error) { return m.core.buildFor(d) }

func (m mutationCore) buildFor(d Dialect) (string, []any, error) {
	c := compiler{dialect: d}
	m.appendMutation(&c)
	return c.result()
}

func (m mutationCore) appendMutation(c *compiler) {
	c.with(m.ctes, m.recursive)
	c.writeString(m.kind)
	c.writeByte(' ')
	c.qualified(m.table.schema, m.table.name)
	var err error
	switch m.kind {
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
	conditions(c, m.table.name, " WHERE ", m.filters)
	if !m.returning {
		return
	}
	c.writeString(" RETURNING ")
	source := m.table.name
	if c.dialect == SQLite {
		source = ""
	}
	if len(m.output) > 0 {
		c.list(source, m.output, ", ")
	} else {
		c.allColumns(source)
	}
}

// Statement is the common execution boundary for reads and writes.
type Statement interface{ Build() (string, []any, error) }

func (q Select[T]) Build() (string, []any, error) { return q.core.buildFor(PostgreSQL) }

func (q Select[T]) BuildFor(d Dialect) (string, []any, error) { return q.core.buildFor(d) }

func (q selectCore) buildFor(d Dialect) (string, []any, error) {
	c := compiler{dialect: d}
	q.appendSQL(&c)
	return c.result()
}

func (m mutationCore) insertSelect(c *compiler) error {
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
	c.writeByte(' ')
	if m.conflict && c.dialect == SQLite {
		// Disambiguate ON CONFLICT from JOIN ... ON for arbitrary SELECTs.
		c.writeString("SELECT * FROM (")
		m.source.write(c)
		c.writeString(") WHERE 1")
	} else {
		m.source.write(c)
	}
	return nil
}

func (m mutationCore) insertValues(c *compiler) error {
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
			v.appendSQL(c, m.table.name)
		}
		c.writeByte(')')
	}
	return nil
}

func (m mutationCore) conflictTarget(c *compiler) error {
	c.writeString(" ON CONFLICT")
	switch {
	case m.constraint != nil:
		if *m.constraint == "" {
			return errors.New("empty conflict constraint")
		}
		c.postgresOnly("ON CONSTRAINT")
		c.writeString(" ON CONSTRAINT ")
		c.ident(*m.constraint)
	case m.indexSQL != nil:
		if m.indexDialect != c.dialect {
			return errors.New("conflict index belongs to a different dialect")
		}
		if len(*m.indexSQL) < 3 || (*m.indexSQL)[0] != '(' {
			return errors.New("expected a catalog conflict target")
		}
		c.writeByte(' ')
		c.writeString(*m.indexSQL)
	case len(m.keys) > 0:
		for i, key := range m.keys {
			if key == "" || slices.Contains(m.keys[:i], key) {
				return fmt.Errorf("invalid conflict column %q", key)
			}
		}
		c.names(m.keys)
		conditions(c, "", " WHERE ", m.indexWhere)
	}
	return nil
}
