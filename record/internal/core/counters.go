package core

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// CounterUpdate is a delta, an association recount or a timestamp touch.
type CounterUpdate[T any] struct {
	field arel.Assignment[any]
	at    *time.Time
	touch string
}

// Add applies a signed delta to the database value, treating NULL as zero.
// Pass a negative delta to decrement without negating the minimum integer.
func Add[T, V, S, A any](n arel.Numeric[*T, V, S, A], delta V) CounterUpdate[T] {
	column := arel.NumberOf(n)
	value := column.Coalesce(arel.Raw[*T, V]([]string{"0"})).Add(delta)
	return CounterUpdate[T]{field: arel.Assignment[any](column.SetExpr(value))}
}

// Recount replaces a counter with the number of related rows visible to
// this statement. Pass a generated reverse or through association.
func Recount[T, V, S, A any](column arel.Numeric[*T, V, S, A], association interface{ CountExpr() arel.Expr[*T, int64] }) CounterUpdate[T] {
	if column == nil || association == nil {
		return CounterUpdate[T]{}
	}
	return CounterUpdate[T]{field: arel.Assignment[any](arel.NumberOf(column).SetCount(association.CountExpr()))}
}

// Touch updates a timestamp with the adapter's clock in a counter write.
func Touch[T any](column Writable[T, time.Time]) CounterUpdate[T] {
	return CounterUpdate[T]{touch: sqlcore.Name(column)}
}

// TouchAt uses the supplied instant in a counter write.
func TouchAt[T any](column Writable[T, time.Time], at time.Time) CounterUpdate[T] {
	return CounterUpdate[T]{at: &at, touch: sqlcore.Name(column)}
}

// WithCounterColumns restricts numeric updates to the generated numeric column list.
// A manually constructed store otherwise uses its normal writable policy.
func (s StoreFor[T, D]) WithCounterColumns(names ...string) StoreFor[T, D] {
	s.counters = append([]string{}, names...)
	return s
}

func (s StoreFor[T, D]) counterFields(updates []CounterUpdate[T]) ([]Assignment[T], error) {
	fields := make([]Assignment[T], 0, len(updates))
	numeric := false
	for _, u := range updates {
		field := Assignment[T](u.field)
		if u.touch == "" {
			if s.counters != nil && !slices.Contains(s.counters, field.Name()) {
				return nil, fmt.Errorf("%s: invalid counter column %q", s.table, field.Name())
			}
			numeric = true
		} else {
			var err error
			field, err = s.touchField(u.touch, u.at, s.touch)
			if err != nil {
				return nil, err
			}
		}
		fields = append(fields, field)
	}
	if !numeric {
		return nil, fmt.Errorf("%s: expected at least one delta or recount", s.table)
	}
	fields, _, err := s.prepareFields(fields, true)
	return fields, err
}

// UpdateCounters returns the updated row. Deltas apply to the current version
// and advance the lock once. A missing row returns the adapter's no-rows error.
func (s StoreFor[T, D]) UpdateCounters(ctx context.Context, db D, keys []any, updates ...CounterUpdate[T]) (T, error) {
	var zero T
	where, err := s.key(keys)
	if err != nil {
		return zero, err
	}
	fields, err := s.counterFields(updates)
	if err != nil {
		return zero, err
	}
	return s.scan(ctx, db, arel.Update[*T](s.schema, s.table).Set(fields...).Where(where...).Returning())
}

// UpdateCountersWhere applies one statement to a filtered table. Use a
// version predicate on the scope when the adjustment depends on an earlier read.
func (s StoreFor[T, D]) UpdateCountersWhere(ctx context.Context, db D, scope arel.Scope[*T], updates ...CounterUpdate[T]) ([]T, error) {
	if scope == nil {
		return nil, fmt.Errorf("%s: missing counter scope", s.table)
	}
	fields, err := s.counterFields(updates)
	if err != nil {
		return nil, err
	}
	return s.updateWhere(ctx, db, arel.Query(scope), fields)
}
