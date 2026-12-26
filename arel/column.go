package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// Column is relative to the current source. Its qualifier is resolved when
// compiling, so a table, alias and function can share the same column set.
type Column[T, V any] string

// Field accepts columns and specialized columns with the same row and value types.
type Field[T, V any] interface {
	Target[T]
	FieldType(V)
	literalEncoder() func(V) ast.Node
}

func (Column[T, V]) literalEncoder() func(V) ast.Node { return nil }

// Predicate is a typed boolean expression for a single source.
type Predicate[T any] ast.Handle[ast.PredCore]

// True is met by every row. Use it to count all of them beside other conditions.
func True[T any]() Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.PredCore{Write: ast.TrueNode, Local: true})
}

func (p Predicate[T]) And(right Predicate[T]) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.Read(p).And(ast.Read(right)))
}

func (p Predicate[T]) Or(right Predicate[T]) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.Read(p).Combine(" OR ", ast.Read(right)))
}

func (p Predicate[T]) Not() Predicate[T] { return ast.Wrap[Predicate[T]](ast.Read(p).Not()) }

func field[T, V any](f Field[T, V]) ast.Node {
	if f == nil {
		return ast.MissingOperand
	}
	return ast.ColumnNode(f.Name())
}

func (col Column[T, V]) compare(op string, rhs ast.Node) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.PredCore{Write: ast.Comparison(ast.ColumnNode(string(col)), op, rhs), Local: true})
}

func (col Column[T, V]) Eq(v V) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.PredCore{Write: ast.Comparison(ast.ColumnNode(string(col)), " = ", ast.Value(v))}.WithEquality(ast.AssignCore{Name: string(col), Value: v}))
}

func (col Column[T, V]) Ne(v V) Predicate[T] { return col.compare(" <> ", ast.Value(v)) }

func (col Column[T, V]) EqColumn(other Field[T, V]) Predicate[T] {
	return col.compare(" = ", field(other))
}

func (col Column[T, V]) NeColumn(other Field[T, V]) Predicate[T] {
	return col.compare(" <> ", field(other))
}

func (col Column[T, V]) IsNull() Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.PredCore{Write: ast.Comparison(ast.ColumnNode(string(col)), " IS NULL", nil)}.WithEquality(ast.AssignCore{Name: string(col)}))
}

func (col Column[T, V]) IsNotNull() Predicate[T] { return col.compare(" IS NOT NULL", nil) }

func (col Column[T, V]) In(values ...V) Predicate[T] {
	return col.Expr().In(values...)
}

func (col Column[T, V]) NotIn(values ...V) Predicate[T] {
	return col.Expr().NotIn(values...)
}

func (e Expr[T, V]) In(values ...V) Predicate[T]    { return e.membership(false, values) }
func (e Expr[T, V]) NotIn(values ...V) Predicate[T] { return e.membership(true, values) }

func (col Expr[T, V]) membership(negated bool, values []V) Predicate[T] {
	params := make([]ast.Node, len(values))
	for i, v := range values {
		params[i] = col.param(v)
	}
	p := ast.InParamsPred(ast.Read(col).Write, negated, params)
	p.Local = ast.Read(col).Local
	return ast.Wrap[Predicate[T]](p)
}

func (col Column[T, V]) InQuery(p Projection[V]) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.InQueryPred(ast.ColumnNode(string(col)), ast.Read(p).Query))
}

func (e Expr[T, V]) NotInQuery(p Projection[V]) Predicate[T] { return e.InQuery(p).Not() }

func (e Expr[T, V]) InQuery(p Projection[V]) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.InQueryPred(ast.Read(e).Write, ast.Read(p).Query))
}

// Ordered adds inequalities and inclusive ranges to [Column].
// Use [Column.Asc] or [Column.Desc] to order the results.
type Ordered[T, V any] struct{ Column[T, V] }

func (col Ordered[T, V]) Gt(v V) Predicate[T]                  { return col.compare(" > ", ast.Value(v)) }
func (col Ordered[T, V]) Gte(v V) Predicate[T]                 { return col.compare(" >= ", ast.Value(v)) }
func (col Ordered[T, V]) Lt(v V) Predicate[T]                  { return col.compare(" < ", ast.Value(v)) }
func (col Ordered[T, V]) Lte(v V) Predicate[T]                 { return col.compare(" <= ", ast.Value(v)) }
func (col Ordered[T, V]) GtColumn(v Field[T, V]) Predicate[T]  { return col.compare(" > ", field(v)) }
func (col Ordered[T, V]) GteColumn(v Field[T, V]) Predicate[T] { return col.compare(" >= ", field(v)) }
func (col Ordered[T, V]) LtColumn(v Field[T, V]) Predicate[T]  { return col.compare(" < ", field(v)) }
func (col Ordered[T, V]) LteColumn(v Field[T, V]) Predicate[T] { return col.compare(" <= ", field(v)) }

func (col Ordered[T, V]) Between(low, high V) Predicate[T] {
	return col.Expr().Between(low, high)
}

func (col Expr[T, V]) Between(low, high V) Predicate[T] {
	p := ast.BetweenPred(ast.Read(col).Write, col.param(low), col.param(high))
	p.Local = ast.Read(col).Local
	return ast.Wrap[Predicate[T]](p)
}

type Text[T any] struct{ Ordered[T, string] }

func TextColumn[T any](name string) Text[T] {
	return Text[T]{Ordered[T, string]{Column[T, string](name)}}
}

func (col Text[T]) Like(pattern string) Predicate[T] {
	return col.compare(" LIKE ", ast.Value(pattern))
}

func (col Text[T]) ILike(pattern string) Predicate[T] {
	return col.compare(" ILIKE ", ast.Value(pattern))
}

type Array[T, V any] struct{ Column[T, []V] }

func (col Array[T, V]) Contains(v V) Predicate[T] {
	return ast.Wrap[Predicate[T]](func() ast.PredCore {
		p := ast.AnyPred(ast.Value(v), ast.ColumnNode(string(col.Column)))
		p.Local = true
		return p
	}())
}

type Order[T any] ast.Handle[ast.OrderCore]

// Asc sorts by this column in ascending order.
func (col Column[T, V]) Asc() Order[T] {
	return ast.Wrap[Order[T]](ast.OrderCore{Write: ast.ColumnNode(string(col)), Dir: " ASC", Column: string(col)})
}

// Desc sorts by this column in descending order. Pass another column to
// Order to break ties.
//
//	Products.Order(Products.InventoryCount.Desc(), Products.ID.Asc())
func (col Column[T, V]) Desc() Order[T] {
	return ast.Wrap[Order[T]](ast.OrderCore{Write: ast.ColumnNode(string(col)), Dir: " DESC", Column: string(col)})
}

// CursorColumn reports the plain base column and direction. Expressions,
// joined references and explicit NULL ordering have no cursor column.
func (o Order[T]) CursorColumn() (name string, descending bool) {
	if ast.Read(o).Nulls != "" {
		return "", false
	}
	return ast.Read(o).Column, ast.Read(o).Dir == " DESC"
}

// Assignment distinguishes omission from an explicit value or SQL NULL.
type Assignment[T any] ast.Handle[ast.AssignCore]

func (a Assignment[T]) Name() string { return ast.Read(a).Name }
func (a Assignment[T]) Value() any   { return ast.Read(a).Value }

func (col Column[T, V]) Set(v V) Assignment[T] {
	return ast.Wrap[Assignment[T]](ast.AssignCore{Name: string(col), Value: v})
}

func (col Column[T, V]) Null() Assignment[T] {
	return ast.Wrap[Assignment[T]](ast.AssignCore{Name: string(col)})
}

// SetPtr assigns SQL NULL for nil and the pointed-to value otherwise.
func (col Column[T, V]) SetPtr(v *V) Assignment[T] {
	if v == nil {
		return col.Null()
	}
	return col.Set(*v)
}

// Name returns the database column name.
func (col Column[T, V]) Name() string { return string(col) }

// FieldName and FieldType implement model.TypedField[Row, V] when the row tag
// is *Row.
func (col Column[T, V]) FieldName(T) string { return string(col) }

func (Column[T, V]) FieldType(V) {}
