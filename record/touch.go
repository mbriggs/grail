package record

import (
	"context"
	"fmt"
	"slices"
	"time"

	"grail/arel"
	"grail/record/internal/txhooks"
)

// Timestamps lists additional timestamp or date columns on a single model.
type Timestamps[T any] []Writable[T, time.Time]

// TouchOptions adds columns to the model's update timestamps. A nil Time
// uses the database statement clock. PreserveLockVersion is for keyed writes
// only. It keeps the expected-version check and skips the increment.
type TouchOptions[T any] struct {
	Columns             Timestamps[T]
	Time                *time.Time
	PreserveLockVersion bool
}

// WithTouchColumns restricts named touches to generated time columns.
func (s StoreFor[T, D]) WithTouchColumns(names ...string) StoreFor[T, D] {
	s.touchable = append([]string{}, names...)
	return s
}

// WithDateColumns identifies date-only fields among the model's timestamps.
func (s StoreFor[T, D]) WithDateColumns(names ...string) StoreFor[T, D] {
	s.dates = slices.Clone(names)
	return s
}

func creationStamp(name string) bool { return name == "created_at" || name == "created_on" }

func (s StoreFor[T, D]) updateStamps() []string {
	var out []string
	for _, names := range [][]string{s.timestamps, s.updateOnly} {
		for _, name := range names {
			if !creationStamp(name) && !slices.Contains(s.keys, name) && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

func (s StoreFor[T, D]) clock(name string, now arel.Expr[T, time.Time]) arel.Expr[T, time.Time] {
	if slices.Contains(s.dates, name) {
		return arel.CalendarDate(now)
	}
	return now
}

func (s StoreFor[T, D]) touchFields(options []TouchOptions[T]) ([]Assignment[T], error) {
	var opts TouchOptions[T]
	if len(options) > 1 {
		return nil, fmt.Errorf("%s: expected at most one TouchOptions", s.table)
	}
	if len(options) == 1 {
		opts = options[0]
	}
	names := s.updateStamps()
	for _, col := range opts.Columns {
		if col == nil {
			return nil, fmt.Errorf("%s: missing timestamp column", s.table)
		}
		name := arel.Name(col)
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%s: no timestamp columns to touch", s.table)
	}
	fields := make([]Assignment[T], 0, len(names))
	for _, name := range names {
		field, err := s.touchField(name, opts.Time, arel.StatementTimestamp[T]())
		if err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}
	return fields, nil
}

func (s StoreFor[T, D]) touchField(name string, at *time.Time, clock arel.Expr[T, time.Time]) (Assignment[T], error) {
	if name == "lock_version" && s.versioned || s.touchable != nil && !slices.Contains(s.touchable, name) {
		return Assignment[T]{}, fmt.Errorf("%s: invalid timestamp column %q", s.table, name)
	}
	col := arel.Column[T, time.Time](name)
	if at == nil {
		return col.SetExpr(s.clock(name, clock)), nil
	}
	if slices.Contains(s.dates, name) {
		// Preserve the supplied calendar day even across a zone boundary.
		return arel.Column[T, string](name).Set(at.Format(time.DateOnly)), nil
	}
	return col.SetExpr(arel.TimestampValue[T](*at)), nil
}

// Touch advances the standard update timestamps.
func (s StoreFor[T, D]) Touch(ctx context.Context, db D, keys ...any) (T, error) {
	return s.TouchFields(ctx, db, keys)
}

// TouchFields checks the same primary key and version as Update.
func (s StoreFor[T, D]) TouchFields(ctx context.Context, db D, keys []any, options ...TouchOptions[T]) (T, error) {
	scope, key, old := s.pendingTouch(db, keys)
	options, err := old.mergeTouch(keys, options)
	if err != nil {
		var zero T
		return zero, err
	}
	row, err := s.writeTouch(ctx, db, keys, options)
	if err == nil && old != nil {
		err = txhooks.Set(scope, key, nil)
	}
	return row, err
}

func (s StoreFor[T, D]) writeTouch(ctx context.Context, db D, keys []any, options []TouchOptions[T]) (T, error) {
	var zero T
	fields, err := s.touchFields(options)
	if err != nil {
		return zero, err
	}
	where, err := s.writeKey(keys)
	if err != nil {
		return zero, err
	}
	writer := s
	if len(options) == 1 && options[0].PreserveLockVersion {
		writer.versioned = false
	}
	fields, _, err = writer.prepareFields(fields, true)
	if err != nil {
		return zero, err
	}
	return s.result(s.scan(ctx, db, arel.Update[T](s.schema, s.table).Set(fields...).Where(where...).Returning()))
}

// TouchWhere advances timestamps and lock versions in one filtered UPDATE.
func (s StoreFor[T, D]) TouchWhere(ctx context.Context, db D, scope arel.Source[T], options ...TouchOptions[T]) ([]T, error) {
	if scope == nil {
		return nil, fmt.Errorf("%s: missing touch scope", s.table)
	}
	if len(options) == 1 && options[0].PreserveLockVersion {
		return nil, fmt.Errorf("%s: PreserveLockVersion requires a keyed touch", s.table)
	}
	fields, err := s.touchFields(options)
	if err != nil {
		return nil, err
	}
	fields, _, err = s.prepareFields(fields, true)
	if err != nil {
		return nil, err
	}
	query := scope.Query()
	if query.IsNone() {
		return []T{}, nil
	}
	m, err := query.Project().FilteredUpdateFor(s.schema, s.table, fields...)
	if err != nil {
		return nil, err
	}
	return s.collectBulk(ctx, db, m.Returning())
}
