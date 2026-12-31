package arel

import (
	"slices"

	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// Target identifies a column in an INSERT list or conflict target.
type Target[T any] interface {
	target(*T) string
	Name() string
}

func (col Column[T, V]) target(*T) string { return string(col) }

func (col Column[T, V]) SetExpr(v Value[T, V]) Assignment[T] {
	var write ast.Node
	if v != nil {
		write = ast.Read(v.Expr()).Write
	}
	if write == nil {
		write = ast.MissingAssignNode
	}
	return ast.Wrap[Assignment[T]](ast.AssignCore{Name: string(col), Expression: write})
}

func (col Column[T, V]) Excluded() Expr[T, V] {
	return expression[T, V](ast.RefNode("excluded", string(col)))
}

func (col Column[T, V]) Default() Assignment[T] {
	return ast.Wrap[Assignment[T]](ast.AssignCore{Name: string(col), Expression: ast.DefaultAssignNode})
}

// Mutation compiles INSERT, UPDATE and DELETE. Build validates the shape before
// returning SQL. UPDATE and DELETE require Where or an explicit AllRows.
type Mutation[T any] ast.Handle[ast.MutationCore]

func Insert[T any](schema, table string) Mutation[T] {
	return ast.Wrap[Mutation[T]](ast.MutationCore{Kind: "INSERT INTO", Table: ast.Source{Schema: schema, Name: table}})
}

func Update[T any](schema, table string) Mutation[T] {
	return ast.Wrap[Mutation[T]](ast.MutationCore{Kind: "UPDATE", Table: ast.Source{Schema: schema, Name: table}})
}

func Delete[T any](schema, table string) Mutation[T] {
	return ast.Wrap[Mutation[T]](ast.MutationCore{Kind: "DELETE FROM", Table: ast.Source{Schema: schema, Name: table}})
}

func (m Mutation[T]) Values(fields ...Assignment[T]) Mutation[T] {
	return m.Rows(fields)
}

// Rows appends a batch in one allocation for the outer list.
func (m Mutation[T]) Rows(batch ...[]Assignment[T]) Mutation[T] {
	m.edit().Rows = slices.Grow(slices.Clip(ast.Read(m).Rows), len(batch))
	for _, row := range batch {
		m.edit().Rows = append(m.edit().Rows, ast.ReadAll(row))
	}
	return m
}

func (m Mutation[T]) DefaultValues() Mutation[T] { m.edit().Defaults = true; return m }

func targetNames[T any](cols []Target[T]) []string {
	names := make([]string, len(cols))
	for i, col := range cols {
		if col != nil {
			names[i] = col.target(nil)
		}
	}
	return names
}

// OnConflict does nothing on conflict unless Set supplies the update list.
func (m Mutation[T]) OnConflict(cols ...Target[T]) Mutation[T] {
	*m.edit() = ast.Read(m).OnConflict(targetNames(cols))
	return m
}

// ConflictWhere is the partial index predicate, separate from DO UPDATE WHERE. Its values
// become part of the SQL, because a database can't match an index to a parameter.
func (m Mutation[T]) ConflictWhere(p ...Predicate[T]) Mutation[T] {
	m.edit().IndexWhere = append(slices.Clip(ast.Read(m).IndexWhere), ast.ReadAll(p)...)
	return m
}

func (m Mutation[T]) OnConstraint(name string) Mutation[T] {
	*m.edit() = ast.Read(m).OnConflict(nil)
	m.edit().Constraint = &name
	return m
}

func (m Mutation[T]) Set(fields ...Assignment[T]) Mutation[T] {
	m.edit().Assignments = append(slices.Clip(ast.Read(m).Assignments), ast.ReadAll(fields)...)
	return m
}

func (m Mutation[T]) Where(p ...Predicate[T]) Mutation[T] {
	m.edit().Filters = append(slices.Clip(ast.Read(m).Filters), ast.ReadAll(p)...)
	return m
}

func (m Mutation[T]) AllRows() Mutation[T] { m.edit().All = true; return m }

func (m Mutation[T]) Returning(items ...Term[T]) Mutation[T] {
	m.edit().Returning = true
	m.edit().Output = nodes(items)
	return m
}

func (m Mutation[T]) Build() (string, []any, error)             { return ast.Read(m).BuildFor(PostgreSQL) }
func (m Mutation[T]) BuildFor(d Dialect) (string, []any, error) { return ast.Read(m).BuildFor(d) }

// Statement is the common execution boundary for reads and writes.
type Statement interface{ Build() (string, []any, error) }

func (q Select[T]) Build() (string, []any, error)             { return ast.Read(q).BuildFor(PostgreSQL) }
func (q Select[T]) BuildFor(d Dialect) (string, []any, error) { return ast.Read(q).BuildFor(d) }
func (x *Mutation[T]) edit() *ast.MutationCore                { return (*ast.Handle[ast.MutationCore])(x).Edit() }
