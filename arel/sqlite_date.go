package arel

import (
	"time"

	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// sqliteDate binds calendar days as YYYY-MM-DD in the supplied location.
// Its Go field type stays time.Time for scans, projections and touches.
type sqliteDate[T any] struct{ Ordered[T, time.Time] }

func sqliteDateColumn[T any](name string) sqliteDate[T] {
	return sqliteDate[T]{Ordered[T, time.Time]{Column[T, time.Time](name)}}
}

func (sqliteDate[T]) literalEncoder() func(time.Time) ast.Node { return ast.DateLiteral }

func (d sqliteDate[T]) Expr() Expr[T, time.Time] {
	return ast.Wrap[Expr[T, time.Time]](ast.Expression[time.Time]{Write: ast.ColumnNode(string(d.Column)), Literal: ast.DateLiteral, Local: true})
}

func (d sqliteDate[T]) SelectFrom(src Scope[T]) Projection[time.Time] {
	return d.Expr().SelectFrom(src)
}

func (d sqliteDate[T]) Set(at time.Time) Assignment[T] {
	return ast.Wrap[Assignment[T]](ast.AssignCore{Name: string(d.Column), Value: at.Format(time.DateOnly)})
}

func (d sqliteDate[T]) SetPtr(at *time.Time) Assignment[T] {
	if at == nil {
		return d.Null()
	}
	return d.Set(*at)
}

func (d sqliteDate[T]) Eq(at time.Time) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.PredCore{Write: ast.Comparison(ast.ColumnNode(string(d.Column)), " = ", ast.DateLiteral(at))}.WithEquality(ast.AssignCore{Name: string(d.Column), Value: at.Format(time.DateOnly)}))
}

func (d sqliteDate[T]) Ne(at time.Time) Predicate[T]             { return d.Expr().Ne(at) }
func (d sqliteDate[T]) Gt(at time.Time) Predicate[T]             { return d.Expr().Gt(at) }
func (d sqliteDate[T]) Gte(at time.Time) Predicate[T]            { return d.Expr().Gte(at) }
func (d sqliteDate[T]) Lt(at time.Time) Predicate[T]             { return d.Expr().Lt(at) }
func (d sqliteDate[T]) Lte(at time.Time) Predicate[T]            { return d.Expr().Lte(at) }
func (d sqliteDate[T]) IsDistinctFrom(at time.Time) Predicate[T] { return d.Expr().IsDistinctFrom(at) }

func (d sqliteDate[T]) IsNotDistinctFrom(at time.Time) Predicate[T] {
	return d.Expr().IsNotDistinctFrom(at)
}

func (d sqliteDate[T]) Between(lo, hi time.Time) Predicate[T] { return d.Expr().Between(lo, hi) }
func (d sqliteDate[T]) In(days ...time.Time) Predicate[T]     { return d.Expr().In(days...) }
func (d sqliteDate[T]) NotIn(days ...time.Time) Predicate[T]  { return d.Expr().NotIn(days...) }

func (d sqliteDate[T]) Coalesce(other Value[T, time.Time]) Expr[T, time.Time] {
	return d.Expr().Coalesce(other)
}

func (d sqliteDate[T]) Min() Expr[T, time.Time] { return d.Expr().Min() }
func (d sqliteDate[T]) Max() Expr[T, time.Time] { return d.Expr().Max() }

// Excluded preserves the SQLite date representation in conflict expressions.
func (d sqliteDate[T]) Excluded() Expr[T, time.Time] {
	return ast.Wrap[Expr[T, time.Time]](ast.Expression[time.Time]{Write: ast.RefNode("excluded", string(d.Column)), Literal: ast.DateLiteral})
}
