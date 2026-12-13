package arel

import "time"

// SQLiteDate binds calendar days as YYYY-MM-DD in the supplied location.
// Its Go field type stays time.Time for scans, projections and touches.
type SQLiteDate[T any] struct{ Ordered[T, time.Time] }

func SQLiteDateColumn[T any](name string) SQLiteDate[T] {
	return SQLiteDate[T]{Ordered[T, time.Time]{Column[T, time.Time](name)}}
}

// Delegate literal comparisons to the stored text representation so Eq
// also supplies the same value to creation from a scoped relation.
func (d SQLiteDate[T]) days() Ordered[T, string] {
	return Ordered[T, string]{Column[T, string](d.Column)}
}

func (d SQLiteDate[T]) literal(at time.Time) node { return value(at.Format(time.DateOnly)) }

func (d SQLiteDate[T]) Set(at time.Time) Assignment[T] {
	return d.days().Set(at.Format(time.DateOnly))
}
func (d SQLiteDate[T]) SetPtr(at *time.Time) Assignment[T] {
	if at == nil {
		return d.Null()
	}
	return d.Set(*at)
}

func (d SQLiteDate[T]) Eq(at time.Time) Predicate[T]  { return d.days().Eq(at.Format(time.DateOnly)) }
func (d SQLiteDate[T]) Ne(at time.Time) Predicate[T]  { return d.days().Ne(at.Format(time.DateOnly)) }
func (d SQLiteDate[T]) Gt(at time.Time) Predicate[T]  { return d.days().Gt(at.Format(time.DateOnly)) }
func (d SQLiteDate[T]) Gte(at time.Time) Predicate[T] { return d.days().Gte(at.Format(time.DateOnly)) }
func (d SQLiteDate[T]) Lt(at time.Time) Predicate[T]  { return d.days().Lt(at.Format(time.DateOnly)) }
func (d SQLiteDate[T]) Lte(at time.Time) Predicate[T] { return d.days().Lte(at.Format(time.DateOnly)) }
func (d SQLiteDate[T]) IsDistinctFrom(at time.Time) Predicate[T] {
	return d.days().IsDistinctFrom(at.Format(time.DateOnly))
}
func (d SQLiteDate[T]) IsNotDistinctFrom(at time.Time) Predicate[T] {
	return d.days().IsNotDistinctFrom(at.Format(time.DateOnly))
}

func (d SQLiteDate[T]) Between(lo, hi time.Time) Predicate[T] {
	return d.days().Between(lo.Format(time.DateOnly), hi.Format(time.DateOnly))
}
func (d SQLiteDate[T]) In(values ...time.Time) Predicate[T] {
	return d.days().In(calendarDays(values)...)
}
func (d SQLiteDate[T]) NotIn(values ...time.Time) Predicate[T] {
	return d.days().NotIn(calendarDays(values)...)
}
func calendarDays(values []time.Time) []string {
	days := make([]string, len(values))
	for i, at := range values {
		days[i] = at.Format(time.DateOnly)
	}
	return days
}
