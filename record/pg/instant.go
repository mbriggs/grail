package pg

import (
	"database/sql"
	"database/sql/driver"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// instant is a time.Time parameter that names the same moment in every column. pgx
// drops the zone when it writes a timestamp without time zone, so the row would hold
// the local clock and read back as another moment. A date keeps its own day.
type instant time.Time

func (t instant) TimestampValue() (pgtype.Timestamp, error) {
	return pgtype.Timestamp{Time: time.Time(t).UTC(), Valid: true}, nil
}

func (t instant) TimestamptzValue() (pgtype.Timestamptz, error) {
	return pgtype.Timestamptz{Time: time.Time(t), Valid: true}, nil
}

func (t instant) DateValue() (pgtype.Date, error) {
	return pgtype.Date{Time: time.Time(t), Valid: true}, nil
}

// Value serves the pgx modes that don't ask PostgreSQL for the column's type.
func (t instant) Value() (driver.Value, error) { return time.Time(t), nil }

// instantList is an array of them.
type instantList []time.Time

func (l instantList) Dimensions() []pgtype.ArrayDimension {
	return []pgtype.ArrayDimension{{Length: int32(len(l)), LowerBound: 1}} //nolint:gosec // PostgreSQL refuses an array this long.
}
func (l instantList) Index(i int) any { return instant(l[i]) }
func (instantList) IndexType() any    { return instant{} }

func (l instantList) Value() (driver.Value, error) { return []time.Time(l), nil }

// nullableInstants is an array whose nil items are NULL.
type nullableInstants []*time.Time

func (l nullableInstants) Dimensions() []pgtype.ArrayDimension {
	return instantList(make([]time.Time, len(l))).Dimensions()
}
func (l nullableInstants) Index(i int) any {
	if l[i] == nil {
		return nil
	}
	return instant(*l[i])
}
func (nullableInstants) IndexType() any { return instant{} }

func (l nullableInstants) Value() (driver.Value, error) { return []*time.Time(l), nil }

// instants replaces times among the arguments, without changing the caller's slice.
func instants(args []any) []any {
	copied := false
	for i, arg := range args {
		next := inUTC(arg)
		if next == nil {
			continue
		}
		if !copied {
			args, copied = slices.Clone(args), true
		}
		args[i] = next
	}
	return args
}

// inUTC returns nil for an argument that can stay as it is.
func inUTC(arg any) any {
	switch t := arg.(type) {
	case time.Time:
		return instant(t)
	case []time.Time:
		if t != nil {
			return instantList(t)
		}
	case []*time.Time:
		if t != nil {
			return nullableInstants(t)
		}
	case sql.NullTime:
		return inUTC(sql.Null[time.Time]{V: t.Time, Valid: t.Valid})
	case sql.Null[time.Time]:
		if t.Valid {
			return instant(t.V)
		}
	case pgx.NamedArgs:
		return namedInstants(t)
	case pgx.StrictNamedArgs:
		return pgx.StrictNamedArgs(namedInstants(t))
	default:
		return stampInUTC(arg)
	}
	return nil
}

func namedInstants(args map[string]any) pgx.NamedArgs {
	args = maps.Clone(args)
	for name, arg := range args {
		if next := inUTC(arg); next != nil {
			args[name] = next
		}
	}
	return args
}

func stampInUTC(arg any) any {
	switch t := arg.(type) {
	case pgtype.Timestamp:
		return utcStamp(t)
	case []pgtype.Timestamp:
		return each(t, utcStamp)
	case pgtype.Range[pgtype.Timestamp]:
		return utcRange(t)
	case []pgtype.Range[pgtype.Timestamp]:
		return each(t, utcRange)
	case multiRange[pgtype.Timestamp]:
		return utcRanges(t)
	case []multiRange[pgtype.Timestamp]:
		return each(t, utcRanges)
	}
	// Generated records use a pointer for a nullable array or range.
	if v := reflect.ValueOf(arg); v.Kind() == reflect.Pointer && !v.IsNil() {
		return inUTC(v.Elem().Interface())
	}
	return nil
}

// each keeps a nil slice, which is NULL rather than an empty array.
func each[S ~[]E, E, F any](list S, change func(E) F) any {
	if list == nil {
		return nil
	}
	out := make([]F, len(list))
	for i, item := range list {
		out[i] = change(item)
	}
	return out
}

func utcStamp(t pgtype.Timestamp) pgtype.Timestamp {
	t.Time = t.Time.UTC()
	return t
}

func utcRange(r pgtype.Range[pgtype.Timestamp]) pgtype.Range[pgtype.Timestamp] {
	r.Lower, r.Upper = utcStamp(r.Lower), utcStamp(r.Upper)
	return r
}

func utcRanges(list multiRange[pgtype.Timestamp]) multiRange[pgtype.Timestamp] {
	if list == nil {
		return nil
	}
	out := make(multiRange[pgtype.Timestamp], len(list))
	for i, r := range list {
		out[i] = utcRange(r)
	}
	return out
}
