package arel

import "time"

// SQLiteDate binds calendar days as YYYY-MM-DD in the supplied location.
// Its Go field type stays time.Time for scans, projections and touches.
type SQLiteDate[T any] struct{ Ordered[T, time.Time] }

func SQLiteDateColumn[T any](name string) SQLiteDate[T] {
	return SQLiteDate[T]{Ordered[T, time.Time]{Column[T, time.Time](name)}}
}

// SQLite stores days as text. PostgreSQL receives the original time.Time
// so pgx can encode it for its native DATE type.
func dateLiteral(at time.Time) node {
	day, native := value(at.Format(time.DateOnly)), value(at)
	return func(c *compiler, s string) {
		if c.dialect == SQLite {
			day(c, s)
		} else {
			native(c, s)
		}
	}
}

func (SQLiteDate[T]) literalEncoder() func(time.Time) node { return dateLiteral }

func (d SQLiteDate[T]) Expr() Expr[T, time.Time] {
	return Expr[T, time.Time]{write: columnNode(string(d.Column)), literal: dateLiteral, local: true}
}

func (d SQLiteDate[T]) SelectFrom(src Scope[T]) Projection[time.Time] {
	return d.Expr().SelectFrom(src)
}

func (d SQLiteDate[T]) Set(at time.Time) Assignment[T] {
	return Assignment[T]{core: assignCore{name: string(d.Column), value: at.Format(time.DateOnly)}}
}
func (d SQLiteDate[T]) SetPtr(at *time.Time) Assignment[T] {
	if at == nil {
		return d.Null()
	}
	return d.Set(*at)
}

func (d SQLiteDate[T]) Eq(at time.Time) Predicate[T] {
	return Predicate[T]{core: predCore{write: comparison(columnNode(string(d.Column)), " = ", dateLiteral(at))}.withEquality(assignCore{name: string(d.Column), value: at.Format(time.DateOnly)})}
}
func (d SQLiteDate[T]) Ne(at time.Time) Predicate[T]             { return d.Expr().Ne(at) }
func (d SQLiteDate[T]) Gt(at time.Time) Predicate[T]             { return d.Expr().Gt(at) }
func (d SQLiteDate[T]) Gte(at time.Time) Predicate[T]            { return d.Expr().Gte(at) }
func (d SQLiteDate[T]) Lt(at time.Time) Predicate[T]             { return d.Expr().Lt(at) }
func (d SQLiteDate[T]) Lte(at time.Time) Predicate[T]            { return d.Expr().Lte(at) }
func (d SQLiteDate[T]) IsDistinctFrom(at time.Time) Predicate[T] { return d.Expr().IsDistinctFrom(at) }
func (d SQLiteDate[T]) IsNotDistinctFrom(at time.Time) Predicate[T] {
	return d.Expr().IsNotDistinctFrom(at)
}
func (d SQLiteDate[T]) Between(lo, hi time.Time) Predicate[T] { return d.Expr().Between(lo, hi) }
func (d SQLiteDate[T]) In(days ...time.Time) Predicate[T]     { return d.Expr().In(days...) }
func (d SQLiteDate[T]) NotIn(days ...time.Time) Predicate[T]  { return d.Expr().NotIn(days...) }
func (d SQLiteDate[T]) Coalesce(other Value[T, time.Time]) Expr[T, time.Time] {
	return d.Expr().Coalesce(other)
}
func (d SQLiteDate[T]) Min() Expr[T, time.Time]  { return d.Expr().Min() }
func (d SQLiteDate[T]) Max() Expr[T, time.Time]  { return d.Expr().Max() }
func (d SQLiteDate[T]) Lead() Expr[T, time.Time] { return d.Expr().Lead() }
func (d SQLiteDate[T]) Lag() Expr[T, time.Time]  { return d.Expr().Lag() }

// Excluded preserves the SQLite date representation in conflict expressions.
func (d SQLiteDate[T]) Excluded() Expr[T, time.Time] {
	return Expr[T, time.Time]{write: refNode("excluded", string(d.Column)), literal: dateLiteral}
}
