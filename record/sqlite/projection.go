package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlrow"
)

// ScanRow executes parameterized SQL and scans the first row on a pool,
// transaction or savepoint. No match returns sql.ErrNoRows. As with
// sql.Row.Scan, use []byte instead of sql.RawBytes for binary data.
func ScanRow(ctx context.Context, db DB, query string, args []any, dest ...any) error {
	for _, d := range dest {
		if _, ok := d.(*sql.RawBytes); ok {
			return fmt.Errorf("sqlite: cannot scan a single row into sql.RawBytes")
		}
	}
	return sqlrow.Scan(ctx, db, query, args, scanDestinations(slices.Clone(dest))...)
}

// RowTo decodes one column with Row.Scan for use with Collect.
// Use RowTo[*string] for nullable text and RowTo[[]byte] for binary data.
func RowTo[T any](row Row) (T, error) {
	var value T
	switch any(&value).(type) {
	case *sql.RawBytes, **sql.RawBytes:
		return value, fmt.Errorf("sqlite: use []byte instead of sql.RawBytes")
	}
	err := row.Scan(&value)
	return value, err
}

// Collect runs parameterized SQL and decodes each row in result order.
// The row belongs to the callback. Scan binary data into []byte, never
// sql.RawBytes. Return an error to stop and discard the entire result.
func Collect[T any](ctx context.Context, db DB, query string, args []any, decode func(Row) (T, error)) ([]T, error) {
	if decode == nil {
		return nil, fmt.Errorf("sqlite: missing row decoder")
	}
	result := []T{}
	err := VisitRows(ctx, db, query, args, func(row Row) error {
		value, err := decode(row)
		if err != nil {
			return err
		}
		result = append(result, value)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ForEach scans each row into dest before calling visit. The next scan
// overwrites the same destinations. Copy values you want to keep.
// A scan, visitor or iteration error stops the query. Earlier visits stand.
func ForEach(ctx context.Context, db DB, query string, args, dest []any, visit func() error) error {
	if visit == nil {
		return fmt.Errorf("sqlite: missing row visitor")
	}
	return VisitRows(ctx, db, query, args, func(row Row) error {
		if err := row.Scan(dest...); err != nil {
			return err
		}
		return visit()
	})
}

type queryRow struct{ Row }

func (r queryRow) Scan(dest ...any) error {
	return r.Row.Scan(scanDestinations(slices.Clone(dest))...)
}

// VisitRows streams checked SQL results using the same time and BLOB
// conversions as generated records. The row is valid only during visit.
func VisitRows(ctx context.Context, db DB, query string, args []any, visit func(Row) error) (failure error) {
	if visit == nil {
		return fmt.Errorf("sqlite: missing row visitor")
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	for rows.Next() {
		if err := visit(queryRow{rows}); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Pluck reads only the selected expressions, without loading associations.
func Pluck[R any](ctx context.Context, db DB, p arel.Selection[R]) ([]R, error) {
	if rows, known, err := arel.KnownRows(p); known {
		if _, _, buildErr := p.BuildFor(arel.SQLite); buildErr != nil {
			return nil, buildErr
		}
		return rows, err
	}
	return Scan(ctx, db, p, p.Destinations)
}

// Pick reads at most one projected row in query order. No match returns sql.ErrNoRows.
func Pick[R any](ctx context.Context, db DB, p arel.Selection[R]) (R, error) {
	var row R
	text, args, buildErr := p.BuildFirstFor(arel.SQLite)
	if buildErr != nil {
		return row, buildErr
	}
	if rows, known, err := arel.KnownRows(p); known {
		if err != nil {
			return row, err
		}
		if len(rows) == 0 {
			return row, sql.ErrNoRows
		}
		return rows[0], nil
	}
	err := sqlrow.Scan(ctx, db, text, args, scanDestinations(p.Destinations(&row))...)
	if err != nil {
		var zero R
		return zero, err
	}
	return row, nil
}

// PluckNull preserves SQL NULL, including empty aggregates and window boundaries.
func PluckNull[V any](ctx context.Context, db DB, p arel.Projection[V]) ([]*V, error) {
	return Pluck(ctx, db, arel.Nullable(p))
}

// PickNull distinguishes a NULL value (nil, nil) from no row (nil, sql.ErrNoRows).
func PickNull[V any](ctx context.Context, db DB, p arel.Projection[V]) (*V, error) {
	return Pick(ctx, db, arel.Nullable(p))
}

// A driver may return text for datetime(6) or for an expression such
// as MAX. Use the same conversion for full records and projections.
// Single-pointer scanners fit directly in the destination interfaces.
func scanDestinations(dest []any) []any {
	for i, d := range dest {
		switch v := d.(type) {
		case *[]byte:
			dest[i] = blobScan[[]byte]{v}
		case **[]byte:
			dest[i] = blobScan[*[]byte]{v}
		case *any:
			dest[i] = blobScan[any]{v}
		case **any:
			dest[i] = blobScan[*any]{v}
		case *time.Time:
			if v != nil {
				dest[i] = (*timestamp)(v)
			}
		case **time.Time:
			if v != nil {
				dest[i] = optionalTimestamp{v}
			}
		}
	}
	return dest
}

// Some drivers report an empty BLOB as []byte(nil). Only an untyped nil
// represents SQL NULL. Normalize before database/sql copies the bytes so
// binding the result again preserves the original storage class.
type blobScan[T any] struct{ dst *T }

func (d blobScan[T]) Scan(src any) error {
	if d.dst == nil {
		return fmt.Errorf("sqlite: nil scan destination")
	}
	if b, ok := src.([]byte); ok && b == nil {
		src = []byte{}
	}
	var dest sql.Null[T]
	if err := dest.Scan(src); err != nil {
		return err
	}
	*d.dst = dest.V
	return nil
}

type optionalTimestamp struct{ dst **time.Time }

func (d optionalTimestamp) Scan(src any) error {
	if src == nil {
		*d.dst = nil
		return nil
	}
	var t timestamp
	if err := t.Scan(src); err != nil {
		return err
	}
	*d.dst = (*time.Time)(&t)
	return nil
}

type timestamp time.Time

func (d *timestamp) Scan(src any) error {
	if b, ok := src.([]byte); ok {
		src = string(b)
	}
	var t time.Time
	switch v := src.(type) {
	case time.Time:
		t = v
	case string:
		var err error
		t, err = parseTimestamp(v)
		if err != nil {
			return fmt.Errorf("sqlite: invalid date or timestamp %q", v)
		}
	default:
		return fmt.Errorf("sqlite: cannot scan %T into time.Time", src)
	}
	*d = timestamp(t)
	return nil
}

// modernc's default binding is time.Time.String. Its optional monotonic
// reading has meaning only in the original process. Accept that suffix
// solely on Go's zoned format, never on ordinary SQL dates or timestamps.
var monotonicReading = regexp.MustCompile(`^[+-][0-9]{1,10}\.[0-9]{9}$`)

func parseTimestamp(value string) (time.Time, error) {
	if t, ok := sqlrow.ParseTimestamp(value); ok {
		return t, nil
	}
	if wall, reading, ok := strings.Cut(value, " m="); ok && monotonicReading.MatchString(reading) {
		value = wall
	}
	// Go repeats the offset when the zone has no name.
	if i := strings.LastIndexByte(value, ' '); i >= 0 && strings.HasSuffix(value[:i], value[i:]) {
		return time.Parse("2006-01-02 15:04:05 -0700", value[:i])
	}
	return time.Parse("2006-01-02 15:04:05 -0700 MST", value)
}
